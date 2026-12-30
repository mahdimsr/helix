package metatrader

import (
	"encoding/json"
	"fmt"
	"helix/database"
	"helix/indicators"
	"helix/models"
	"helix/notification"
	"helix/table"
	"helix/walking"
	"io"
	"log"
	"math"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/joho/godotenv"
)

var slCount int

func Handle(conn net.Conn) {

	defer func(conn net.Conn) {
		err := conn.Close()
		if err != nil {
			log.Fatal(err)
		}
	}(conn)
	client := NewMT5Client(conn)

	ticker := time.NewTicker(15 * time.Minute)
	defer ticker.Stop()

	tickerSec := time.NewTicker(3 * time.Minute)
	defer tickerSec.Stop()

	ticker1h := time.NewTicker(6 * time.Minute)
	defer ticker1h.Stop()

	ticker3h := time.NewTicker(7 * time.Minute)
	defer ticker3h.Stop()

	ticker24h := time.NewTicker(8 * time.Minute)
	defer ticker24h.Stop()

	scheduleTicker1h := time.NewTicker(1 * time.Hour)
	defer scheduleTicker1h.Stop()

	scheduleTicker3h := time.NewTicker(3 * time.Hour)
	defer scheduleTicker3h.Stop()

	scheduleTicker24h := time.NewTicker(1 * time.Hour)
	defer scheduleTicker24h.Stop()

	_ = godotenv.Load()

	tpPnlValue := getEnvFloat("TP_PNL", 20.0)
	slPnlValue := getEnvFloat("SL_PNL", 2.0)

	symbol := os.Getenv("SYMBOL")
	timeframe := os.Getenv("TIMEFRAME")
	candlesCount := 3
	slCount = 0

	riskFreeApplied := make(map[int64]bool)
	twentyPercentApplied := make(map[int64]bool)
	pendingOrders := make(map[string]database.OrderInfo)

	lastSpread := map[int64]float64{}
	var lastBalance float64

	ticketRepo, err := database.NewFileRepository("tickets.json")
	if err != nil {
		log.Fatal("Failed to initialize ticket repository:", err)
	}

	gate := NewTradingGate(os.Getenv("GATE_URL"))
	gate.Refresh()

	report := NewReportService(os.Getenv("REPORT_URL"))

	pending := make(map[string]pendingReport)
	defaultChatID := os.Getenv("TELEGRAM_REPORT_ID")

	requestReport := func(period string, count int) {
		res, err := report.Check(period)
		if err != nil {
			log.Println("❌ report check failed:", err)
			return
		}
		if !res.Available {
			log.Printf("⏸️ report %s not available, skipping", period)
			return
		}
		pending[period] = pendingReport{chatID: strconv.FormatInt(res.ChatID, 10)}
		requestHistory(*client, count)
	}

	requestScheduled := func(period string, count int) {
		if defaultChatID == "" {
			log.Println("❌ REPORT_DEFAULT_CHAT_ID is empty")
			return
		}
		// اگر درخواست on-demand همین period در جریان است، دست نزن
		if _, busy := pending[period]; busy {
			return
		}
		pending[period] = pendingReport{chatID: defaultChatID, scheduled: true}
		requestHistory(*client, count)
	}

	popChat := func(period string) (pendingReport, bool) {
		p, ok := pending[period]
		delete(pending, period)
		return p, ok
	}

	requestCandles(*client, symbol, timeframe, candlesCount)
	time.Sleep(50 * time.Millisecond)
	inquiryOpenOrders(*client, ticketRepo)

	var shot orderShotBuffer
	lines := make(chan string)
	readErr := make(chan error)
	go func() {
		for {
			line, err := client.ReadResponse()
			if err != nil {
				readErr <- err
				return
			}
			lines <- line
		}
	}()

	for {
		select {
		case <-tickerSec.C:
			time.Sleep(50 * time.Millisecond)
			inquiryOpenOrders(*client, ticketRepo)
		case <-ticker1h.C:
			gate.Refresh()
			requestReport("1h", 10)
		case <-ticker3h.C:
			requestReport("3h", 20)
		case <-ticker24h.C:
			requestReport("24h", 50)
		case <-scheduleTicker1h.C:
			requestScheduled("1h", 10)
		case <-scheduleTicker3h.C:
			requestScheduled("3h", 20)
		case <-scheduleTicker24h.C:
			now := time.Now()
			hour := now.Hour()
			if hour == 23 {
				requestScheduled("24h", 50)
			}
		case <-ticker.C:

			fmt.Println("Requesting Candle")
			time.Sleep(300 * time.Millisecond)

			requestCandles(*client, symbol, timeframe, candlesCount)

			time.Sleep(50 * time.Millisecond)

			fmt.Println("Inquiry Order")
			inquiryOpenOrders(*client, ticketRepo)
		case err := <-readErr:
			if err == io.EOF {
				log.Println("connection closed by EA (EOF)")
				return
			}
			log.Println("read error:", err)
			return

		case line := <-lines:

			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}

			if strings.HasPrefix(line, `{"type":"SHOT",`) {
				shot.receive(line)
				continue
			}

			var result SocketResult
			if err := json.Unmarshal([]byte(line), &result); err != nil {
				log.Println("JSON parse error:", err)
				continue
			}

			log.Printf("Result type is %s", result.Type)

			if result.Type == "CANDLES" {
				candles := result.fetchDataAsCandle()

				fmt.Printf("Fetch COUNT %d candles \n", len(candles))

				time.Sleep(300 * time.Millisecond)
				orderBalance := max(lastBalance, 700)
				if gate.IsActive() {
					evaluateStrategy(symbol, candles, *client, ticketRepo, orderBalance, tpPnlValue, slPnlValue, pendingOrders)
				} else {
					log.Println("⏸️ trading disabled by API, skipping signal")
				}

			}

			if result.Type == "ORDER" {
				orderResult := result.fetchDataAsOrder()

				log.Printf("🔍 Searching for match: Side=%s, PendingCount=%d", orderResult.Side, len(pendingOrders))

				var matchedInfo *database.OrderInfo
				var matchedKey string

				for k, pInfo := range pendingOrders {
					log.Printf("  - Pending: key=%s side=%s placed=%s", k, pInfo.Side, pInfo.PlacedAt.Format("15:04:05"))

					if pInfo.Side == orderResult.Side {
						if matchedInfo == nil || pInfo.PlacedAt.After(matchedInfo.PlacedAt) {
							matchedInfo = &pInfo
							matchedKey = k
						}
					}
				}

				if matchedInfo != nil {
					log.Printf("✅ Matched! Ticket=%d Side=%s RequestedPrice=%.5f",
						orderResult.Ticket, matchedInfo.Side, matchedInfo.RequestedPrice)

					matchedInfo.Ticket = orderResult.Ticket
					matchedInfo.Ticket = orderResult.Ticket
					matchedInfo.Status = database.OrderStatusOpen
					matchedInfo.ExecutedPrice = orderResult.Price
					matchedInfo.CloseProcessed = false
					matchedInfo.CloseNotifiedAt = nil

					err = ticketRepo.SaveOrder(*matchedInfo)
					if err != nil {
						log.Printf("❌ Save Order error for ticket %d: %v", matchedInfo.Ticket, err)
					} else {
						log.Printf("💾 Successfully saved order %d to file", matchedInfo.Ticket)
					}
					delete(pendingOrders, matchedKey)
				} else {
					log.Printf("⚠️ No match found for Side=%s", orderResult.Side)
				}
			}

			if result.Type == "UPDATE_ORDER" {
				println("update sl received")
			}

			if result.Type == "INQUIRY" {

				order := result.fetchDataAsOrder()

				if !order.SUCCESS {
					log.Println("Order/Ticket not found:", order.Ticket)
					continue
				}

				// تفسیر Retcode به عنوان وضعیت
				switch order.Retcode {
				case 1000:

					// check profit to handle order
					if order.SpreadPoints > 0 {
						lastSpread[order.Ticket] = order.SpreadPoints
					}

					//comment := order.ParsComment()

					//profitString := comment["PRF"]
					//profitFloat, _ := strconv.ParseFloat(strings.TrimSpace(profitString), 64)

					// by pnl
					/*if profitFloat > 7 {
						closeOrder(*client, order.Ticket)
					}*/

					/*if profitFloat < -(slPnlValue * 0.9) {
						closeOrder(*client, order.Ticket)
					}*/

					progressPercent := calculateTPProgress(order.EntryPrice, order.Tp, order.Price)
					log.Printf("progress: %.2f%%", progressPercent)

					/*telegramApiKey := os.Getenv("TELEGRAM_API_KEY")
					telegramChatId := os.Getenv("TELEGRAM_RESULT_ID")
					appName := os.Getenv("APP_NAME")
					telegramService := notification.NewTelegramService(telegramApiKey)

					// by percentage
					riskFreeSl := riskFree(order, 0.3)
					if isInRange(progressPercent, 10, 20) {
						log.Printf("Risk free price: %.2f", riskFreeSl)

						_, ok := riskFreeApplied[order.Ticket]

						if !ok {
							err = updateOrder(*client, order.Ticket, riskFreeSl, order.Tp)
							if err != nil {
								text := fmt.Sprintf(
									"<b>ST Moved</b> \n"+
										"🆔 Ticket ID: #%d \n"+
										"🔣 Symbol: %s \n"+
										"📱 App: %s\n"+
										"📐 New SL: %.2f"+
										"📐 New Tp: %.2f"+
										"🗽 State: %s",
									order.Ticket, symbol, appName, riskFreeSl, order.Tp, "Risk Free")

								telegramService.SendMessage(telegramChatId, text, "HTML")

								riskFreeApplied[order.Ticket] = true
							}
						}
					}

					if isInRange(progressPercent, 30, 40) {

						newSl := CalculatePriceAtPercent(order.EntryPrice, order.Tp, 20)
						_, twentyPercentExists := twentyPercentApplied[order.Ticket]
						if !twentyPercentExists {

							err = updateOrder(*client, order.Ticket, newSl, order.Tp)
							if err != nil {
								text := fmt.Sprintf(
									"<b>ST Moved</b> \n"+
										"🆔 Ticket ID: #%d \n"+
										"🔣 Symbol: %s \n"+
										"📱 App: %s\n"+
										"📐 New SL: %.2f"+
										"📐 New Tp: %.2f"+
										"🗽 State: %s",
									order.Ticket, symbol, appName, newSl, order.Tp, "Price at 30% of Tp")

								telegramService.SendMessage(telegramChatId, text, "HTML")

								twentyPercentApplied[order.Ticket] = true
							}
						}
					}

					if progressPercent > 70 {

						newSl := CalculatePriceAtPercent(order.EntryPrice, order.Tp, 50)
						newTp := order.ModifyTPByPercentage(5)

						err = updateOrder(*client, order.Ticket, newSl, newTp)
						if err != nil {
							log.Printf("Error updating order: %v", err)
						}

						text := fmt.Sprintf(
							"<b>ST Moved</b> \n"+
								"🆔 Ticket ID: #%d \n"+
								"🔣 Symbol: %s \n"+
								"📱 App: %s\n"+
								"📐 New SL: %.2f\n"+
								"📐 New Tp: %.2f\n"+
								"🗽 State: %s\n",
							order.Ticket, symbol, appName, newSl, order.Tp, "Tp Increase")

						log.Printf("telegram msg: %s", text)

						telegramService.SendMessage(telegramChatId, text, "HTML")

						err = ticketRepo.UpdateOrderPartial(order.Ticket, func(info *database.OrderInfo) {
							info.RequestedTP = newTp
							info.RequestedSL = newSl
						})

						if err != nil {
							log.Printf("Error updating ticket %d: %v", order.Ticket, err)
						}
					}*/

				case 2000:
					localOrder, exists := ticketRepo.GetOrder(order.Ticket)

					if !exists {
						log.Printf(
							"❌ Local order not found: %d",
							order.Ticket,
						)
						continue
					}

					if localOrder.Status == database.OrderStatusClosed &&
						localOrder.CloseProcessed &&
						localOrder.CloseNotifiedAt != nil {

						log.Printf(
							"⏭️ Order already processed: %d",
							order.Ticket,
						)

						continue
					}

					log.Printf(
						"🔒 Position CLOSED: %d",
						order.Ticket,
					)

					log.Printf("🔒 Position CLOSED. Close Price: %.5f | Info: %s", order.Price, order.Comment)

					notionalUSD := order.Volume * 10 * order.EntryPrice

					fmt.Printf("MT Order: %v \n", order)
					fmt.Printf("MT SL: %f | TP: %f | Equity: %.2f | Entry: %.2f | Volume: %.2f | notation: %.2f\n", order.Sl, order.Tp, order.Equity, order.EntryPrice, order.Volume, notionalUSD)

					spread := order.SpreadPoints
					if s, ok := lastSpread[order.Ticket]; ok {
						spread = s
						delete(lastSpread, order.Ticket)
					}

					fillTime := fmtTS(order.FillTime)
					closeTime := fmtTS(order.CloseTime)

					log.Printf("ticket=%d fill=%.5f @%s close=%.5f @%s spread=%.1f pts",
						order.Ticket, order.FillPrice, fillTime,
						order.ClosePrice, closeTime, spread)

					comment := order.ParsComment()

					profitString := comment["PRF"]
					profit, _ := strconv.ParseFloat(profitString, 64)
					balance := order.Balance
					balanceBeforeTrade := balance - profit
					lastBalance = balance

					telegramApiKey := os.Getenv("TELEGRAM_API_KEY")
					telegramChatId := os.Getenv("TELEGRAM_RESULT_ID")
					appName := os.Getenv("APP_NAME")

					telegramService := notification.NewTelegramService(telegramApiKey)

					var orderResult string
					var expectedClosePrice float64
					var realClosePrice float64

					if profit > 0 {
						log.Println("🎯 Closed by Take Profit!")
						orderResult = "TP"
						expectedClosePrice = localOrder.RequestedTP
						slCount = 0
					} else {
						log.Println("🛑 Closed by Stop Loss!")
						orderResult = "SL"
						expectedClosePrice = localOrder.RequestedSL
						slCount = slCount + 1
					}

					realClosePrice = order.ClosePrice
					closedAt := time.Unix(int64(order.CloseTime), 0).UTC()
					err = ticketRepo.UpdateOrderPartial(
						order.Ticket,
						func(info *database.OrderInfo) {

							info.Status = database.OrderStatusClosed

							info.ClosedAt = &closedAt
							info.ClosePrice = realClosePrice
							info.CloseReason = orderResult
							info.Profit = profit
						},
					)

					if err != nil {

						log.Printf(
							"❌ Failed to update closed order #%d: %v",
							order.Ticket,
							err,
						)

						continue
					}

					involvedVolume := (notionalUSD / order.Equity) * 100

					text := fmt.Sprintf(
						"<b>Close</b> \n"+
							"🆔 Ticket ID: #%d \n"+
							"🔣 Symbol: %s \n"+
							"📱 App: %s\n"+
							"🎯 Target: %s\n"+
							"💵 Gain(dollar): %.3f\n"+
							"💳 Balance Before: %0.2f \n"+
							"💳 Balance After: %0.2f \n"+
							"⏲️ Time: %s\n"+
							"💴 RealClosePrice: %.5f\n"+
							"💶 ExpectedClosePrice: %.5f\n"+
							"😡 SL Count: %d\n"+
							"🔉 Involved Volume: %.2f%%\n",
						order.Ticket, symbol, appName, orderResult, profit, balanceBeforeTrade, balance, closeTime, realClosePrice, expectedClosePrice, slCount, involvedVolume)

					telegramService.SendMessage(telegramChatId, text, "HTML")

					fmt.Printf("telegram msg: \n %s", text)
					notifiedAt := time.Now().UTC()

					err = ticketRepo.UpdateOrderPartial(
						order.Ticket,
						func(info *database.OrderInfo) {

							info.CloseNotifiedAt = &notifiedAt
						},
					)

					absSlValue := math.Abs(slPnlValue)
					absProfit := math.Abs(profit)

					if orderResult == "SL" && absProfit > absSlValue {

						mobile := os.Getenv("MOBILE")
						sms := notification.NewKavenegarService(os.Getenv("SMS_API_KEY"))
						sms.SendVerificationSMS(
							mobile,
							"pulse-bad-sl",
							map[string]string{
								"token":   strings.ReplaceAll(appName, " ", "-"),
								"token2":  fmt.Sprintf("%d", order.Ticket),
								"token3":  fmt.Sprintf("(%.2f-%.2f)", absProfit, absSlValue),
								"token10": fmt.Sprintf("%.2f", balance),
								"token20": closeTime,
							},
						)
					}

					delete(riskFreeApplied, order.Ticket)
					delete(twentyPercentApplied, order.Ticket)
					//err := ticketRepo.RemoveTicket(order.Ticket)
					if err != nil {
						fmt.Println("Remove Ticket error: ", err)
					}

				case 3000:
					log.Println("❌ Ticket not found in history or active positions.")
				}
			}

			if result.Type == "HISTORY_1h" {
				p, ok := popChat("1h")
				if !ok {
					log.Println("⚠️ history received but no report request pending, skipping")
					continue
				}
				chatId := p.chatID

				log.Println("📥 Received trade history from MT5")

				var trades []HistoryTrade
				// فرض بر این است که result.Data به صورت raw json array است
				// اگر ساختار SocketResult شما متفاوت است، آن را تطبیق دهید
				dataBytes, _ := json.Marshal(result.Data)
				if err := json.Unmarshal(dataBytes, &trades); err != nil {
					log.Println("❌ Failed to parse history JSON:", err)
					continue
				}

				if len(trades) == 0 {
					log.Println("⚠️ No closed trades found in the requested period.")
					continue
				}

				// تبدیل به فرمت مورد نیاز اکسل
				livetrades := make([]walking.WalkForwardTrade, 0, len(trades))
				oneHoursBefore := time.Now().Add(-1 * time.Hour).Unix()
				for _, t := range trades {

					if t.OpenTime < oneHoursBefore {
						continue
					}

					livetrades = append(livetrades, walking.WalkForwardTrade{
						EntryTime:  t.OpenTime,
						ExitTime:   t.CloseTime,
						Type:       t.Type,
						EntryPrice: t.OpenPrice,
						ExitPrice:  t.ClosePrice,
						TP:         t.TP,
						SL:         t.SL,
						PnL:        t.Profit,
					})
				}

				if len(livetrades) > 0 {
					for _, livetrade := range livetrades {

						t := time.Unix(livetrade.EntryTime, 0).UTC()
						fmt.Println(t.Format("2006-01-02 15:04:05"))

					}

					// ۱. ساخت فایل اکسل (با اس
					//تفاده از تابع GenerateExcelFile که قبلاً نوشتیم)
					excelData, err := table.GenerateExcelFileWithBacktest(livetrades, livetrades)
					if err != nil {
						log.Println("❌ Error generating Excel:", err)
						continue
					}

					// ۲. ارسال به تلگرام
					telegramApiKey := os.Getenv("TELEGRAM_API_KEY")
					appName := os.Getenv("APP_NAME")
					telegramChatId := chatId

					wins := 0
					for _, livetrade := range livetrades {
						if livetrade.PnL > 0 {
							wins = wins + 1
						}
					}

					winrate := (wins / len(livetrades)) * 100
					oneHourBeforeString := time.Now().Add(-1 * time.Hour).Format("2006-01-02 15:04")
					nowString := time.Now().Format("2006-01-02 15:04")

					caption := fmt.Sprintf("report: %s \n strategy: %s | timeframe: %s \n winrate: %.2f | trades: %d \n start: %s \n end: %s",
						"1 hour",
						appName,
						"15m",
						float64(winrate),
						len(livetrades),
						oneHourBeforeString,
						nowString)

					// استفاده از تابع SendExcelToTelegram که قبلاً طراحی کردیم
					err = table.SendExcelToTelegram(telegramApiKey, telegramChatId, excelData, caption)
					if err != nil {
						log.Println("❌ Failed to send Excel to Telegram:", err)
					} else {
						log.Println("✅ 3-Hour Excel report sent to Telegram successfully!")
					}

					if !p.scheduled {
						if _, err := report.Clear("1h"); err != nil {
							log.Println("❌ report clear failed:", err)
						}
					}
				}
			}

			if result.Type == "HISTORY_3h" {
				p, ok := popChat("3h")
				if !ok {
					log.Println("⚠️ history received but no report request pending, skipping")
					continue
				}
				chatId := p.chatID

				log.Println("📥 Received trade history from MT5")

				var trades []HistoryTrade
				// فرض بر این است که result.Data به صورت raw json array است
				// اگر ساختار SocketResult شما متفاوت است، آن را تطبیق دهید
				dataBytes, _ := json.Marshal(result.Data)
				if err := json.Unmarshal(dataBytes, &trades); err != nil {
					log.Println("❌ Failed to parse history JSON:", err)
					continue
				}

				if len(trades) == 0 {
					log.Println("⚠️ No closed trades found in the requested period.")
					continue
				}

				// تبدیل به فرمت مورد نیاز اکسل
				livetrades := make([]walking.WalkForwardTrade, 0, len(trades))
				rabbitTrades := make([]notification.HistoryTrade, 0, len(trades))

				threeHoursBefore := time.Now().Add(-3 * time.Hour).Unix()

				atr := getEnvFloat("ATR", 0)
				sens := getEnvFloat("SENSITIVITY", 0)
				tp := getEnvFloat("TP_PNL", 0)
				sl := getEnvFloat("SL_PNL", 0)
				metaInfo := os.Getenv("META_INFO")

				for _, t := range trades {

					if t.CloseTime < threeHoursBefore {
						continue
					}

					livetrades = append(livetrades, walking.WalkForwardTrade{
						EntryTime:  t.OpenTime,
						ExitTime:   t.CloseTime,
						Type:       t.Type,
						EntryPrice: t.OpenPrice,
						ExitPrice:  t.ClosePrice,
						TP:         t.TP,
						SL:         t.SL,
						PnL:        t.Profit,
					})

					rabbitTrades = append(rabbitTrades, notification.HistoryTrade{
						Ticket:     t.Ticket,
						OpenTime:   t.OpenTime,
						CloseTime:  t.CloseTime,
						Type:       t.Type,
						OpenPrice:  t.OpenPrice,
						ClosePrice: t.ClosePrice,
						TP:         t.TP,
						SL:         t.SL,
						Profit:     t.Profit,
						Balance:    t.Balance,
						Volume:     t.Volume,
						Symbol:     symbol,
						Comment:    fmt.Sprintf("ATR:%d|SENS:%d|TP:%.2f|SL:%.2f|ID:%d|Account:%s", int(atr), int(sens), tp, sl, t.Ticket, metaInfo),
					})
				}

				if len(livetrades) > 0 {
					for _, livetrade := range livetrades {

						t := time.Unix(livetrade.EntryTime, 0).UTC()
						fmt.Println(t.Format("2006-01-02 15:04:05"))

					}

					// ۱. ساخت فایل اکسل (با اس
					//تفاده از تابع GenerateExcelFile که قبلاً نوشتیم)
					excelData, err := table.GenerateExcelFileWithBacktest(livetrades, livetrades)
					if err != nil {
						log.Println("❌ Error generating Excel:", err)
						continue
					}

					// ۲. ارسال به تلگرام
					telegramApiKey := os.Getenv("TELEGRAM_API_KEY")
					appName := os.Getenv("APP_NAME")
					telegramChatId := chatId

					wins := 0
					for _, livetrade := range livetrades {
						if livetrade.PnL > 0 {
							wins = wins + 1
						}
					}

					winrate := (wins / len(livetrades)) * 100
					oneHourBeforeString := time.Now().Add(-3 * time.Hour).Format("2006-01-02 15:04")
					nowString := time.Now().Format("2006-01-02 15:04")

					caption := fmt.Sprintf("report: %s \n strategy: %s | timeframe: %s \n winrate: %.2f | trades: %d \n start: %s \n end: %s",
						"3 hour",
						appName,
						"15m",
						float64(winrate),
						len(livetrades),
						oneHourBeforeString,
						nowString)

					rabbit, err := notification.NewRabbit(notification.RabbitConfig{
						URL:   os.Getenv("RABBIT_URL"),
						Queue: os.Getenv("RABBIT_QUEUE"),
					})

					if err != nil {
						log.Fatalf("Failed to connect to RabbitMQ: %s", err)
					}

					err = rabbit.SendHistoryTrades(rabbitTrades)
					if err != nil {
						log.Fatalf("Failed to send test data: %s", err)
					}
					defer rabbit.Close()

					// استفاده از تابع SendExcelToTelegram که قبلاً طراحی کردیم
					err = table.SendExcelToTelegram(telegramApiKey, telegramChatId, excelData, caption)
					if err != nil {
						log.Println("❌ Failed to send Excel to Telegram:", err)
					} else {
						log.Println("✅ 3-Hour Excel report sent to Telegram successfully!")
					}

					if !p.scheduled {
						if _, err := report.Clear("3h"); err != nil {
							log.Println("❌ report clear failed:", err)
						}
					}
				}
			}

			if result.Type == "HISTORY_24h" {
				p, ok := popChat("24h")
				if !ok {
					log.Println("⚠️ history received but no report request pending, skipping")
					continue
				}
				chatId := p.chatID

				log.Println("📥 Received trade history from MT5")

				var trades []HistoryTrade
				var todayTrades []HistoryTrade

				// فرض بر این است که result.Data به صورت raw json array است
				// اگر ساختار SocketResult شما متفاوت است، آن را تطبیق دهید
				dataBytes, _ := json.Marshal(result.Data)
				if err := json.Unmarshal(dataBytes, &trades); err != nil {
					log.Println("❌ Failed to parse history JSON:", err)
					continue
				}

				if len(trades) == 0 {
					log.Println("⚠️ No closed trades found in the requested period.")
					continue
				}

				// تبدیل به فرمت مورد نیاز اکسل
				livetrades := make([]walking.WalkForwardTrade, 0, len(trades))
				twentyHourBefore := time.Now().Add(-24 * time.Hour).Unix()

				balanceLabels := make([]string, 0, len(trades))
				balanceValues := make([]float64, 0, len(trades))

				for _, t := range trades {

					if t.OpenTime < twentyHourBefore {
						continue
					}

					balanceLabels = append(balanceLabels, time.Unix(t.CloseTime, 0).UTC().Format("15:04"))
					balanceValues = append(balanceValues, t.Balance)

					todayTrades = append(todayTrades, t)

					livetrades = append(livetrades, walking.WalkForwardTrade{
						EntryTime:  t.OpenTime,
						ExitTime:   t.CloseTime,
						Type:       t.Type,
						EntryPrice: t.OpenPrice,
						ExitPrice:  t.ClosePrice,
						TP:         t.TP,
						SL:         t.SL,
						PnL:        t.Profit,
					})
				}

				for i, j := 0, len(balanceLabels)-1; i < j; i, j = i+1, j-1 {
					balanceLabels[i], balanceLabels[j] = balanceLabels[j], balanceLabels[i]
					balanceValues[i], balanceValues[j] = balanceValues[j], balanceValues[i]
				}

				if len(livetrades) > 0 {
					for _, livetrade := range livetrades {

						t := time.Unix(livetrade.EntryTime, 0).UTC()
						fmt.Println(t.Format("2006-01-02 15:04:05"))

					}

					// ۱. ساخت فایل اکسل (با اس
					//تفاده از تابع GenerateExcelFile که قبلاً نوشتیم)
					excelData, err := table.GenerateExcelFileWithBacktest(livetrades, livetrades)
					if err != nil {
						log.Println("❌ Error generating Excel:", err)
						continue
					}

					// ۲. ارسال به تلگرام
					telegramApiKey := os.Getenv("TELEGRAM_API_KEY")
					appName := os.Getenv("APP_NAME")
					telegramChatId := chatId

					wins := 0
					for _, livetrade := range livetrades {
						if livetrade.PnL > 0 {
							wins = wins + 1
						}
					}

					winrate := (wins / len(livetrades)) * 100
					twentyHourBeforeString := time.Now().Add(-24 * time.Hour).Format("2006-01-02 15:04")
					nowString := time.Now().Format("2006-01-02 15:04")

					caption := fmt.Sprintf("report: %s \n strategy: %s | timeframe: %s \n winrate: %.2f | trades: %d \n start: %s \n end: %s",
						"24 hour",
						appName,
						"15m",
						float64(winrate),
						len(livetrades),
						twentyHourBeforeString,
						nowString)

					// استفاده از تابع SendExcelToTelegram که قبلاً طراحی کردیم
					err = table.SendExcelToTelegram(telegramApiKey, telegramChatId, excelData, caption)
					if err != nil {
						log.Println("❌ Failed to send Excel to Telegram:", err)
					} else {
						log.Println("✅ 24-Hour Excel report sent to Telegram successfully!")
					}

					if !p.scheduled {
						if _, err := report.Clear("24h"); err != nil {
							log.Println("❌ report clear failed:", err)
						}
					}
					/*chartCaption := fmt.Sprintf("Balance Chart %s", appName)
					chartURL, err := table.BuildBalanceChartURL(balanceLabels, balanceValues)
					if err != nil {
						log.Println("❌ Failed to build balance chart:", err)
					} else if err := table.SendTelegramPhotoURL(telegramApiKey, telegramChatId, chartURL, chartCaption); err != nil {
						log.Println("❌ Failed to send chart to Telegram:", err)
					}*/

				}

				firstTrade := trades[0]
				lastTrade := trades[0]

				if len(todayTrades) > 0 {
					firstTrade = todayTrades[len(todayTrades)-1]
					lastTrade = todayTrades[0]
				}

				today := time.Now().UTC().Format("2006-01-02")

				mobile := os.Getenv("MOBILE")
				appName := os.Getenv("APP_NAME")
				sms := notification.NewKavenegarService(os.Getenv("SMS_API_KEY"))
				messageTitle := fmt.Sprintf("%s", strings.ReplaceAll(appName, " ", "-"))

				telegramApiKey := os.Getenv("TELEGRAM_API_KEY")
				telegramChatId := os.Getenv("TELEGRAM_RESULT_ID")
				telegramService := notification.NewTelegramService(telegramApiKey)

				text := fmt.Sprintf(
					"<b>Daily Balance Report</b> \n"+
						"📱 App: %s\n"+
						"💳 Start Of Day: %0.2f \n"+
						"💳 End Of Day: %0.2f \n"+
						"📅 Date: %s \n",
					messageTitle, firstTrade.Balance, lastTrade.Balance, today)
				telegramService.SendMessage(telegramChatId, text, "HTML")

				sms.SendVerificationSMS(
					mobile,
					"bot-daily-report",
					map[string]string{
						"token":   messageTitle,
						"token2":  fmt.Sprintf("%.2f", firstTrade.Balance),
						"token3":  fmt.Sprintf("%.2f", lastTrade.Balance),
						"token10": today,
					},
				)
			}
		}
	}
}

func placeOrder(client MTClient, symbol string, signal string, lot, volume, price, tp, sl, tpPnl, slPnl float64) database.OrderInfo {

	// PLACE_ORDER|symbol|side|lot|tp|sl
	cmd := fmt.Sprintf("PLACE_ORDER|%s|%s|%.3f|%.3f|%.3f", symbol, signal, lot, tp, sl)
	err := client.SendCommand(cmd)
	if err != nil {
		log.Println("place order failed: ", err)
	}

	telegramApiKey := os.Getenv("TELEGRAM_API_KEY")
	telegramChatId := os.Getenv("TELEGRAM_CHAT_ID")
	appName := os.Getenv("APP_NAME")

	var sideDisplay string
	switch signal {
	case "BUY":
		sideDisplay = "⬆️ BUY"
	case "SELL":
		sideDisplay = "⬇️ SELL"
	}

	info := database.OrderInfo{
		Symbol:          symbol,
		Side:            signal,
		RequestedPrice:  price,
		RequestedTP:     tp,
		RequestedSL:     sl,
		RequestedLot:    lot,
		RequestedVolume: volume,
		TPPnl:           tpPnl,
		SLPnl:           slPnl,
		PlacedAt:        time.Now(),
	}

	telegramService := notification.NewTelegramService(telegramApiKey)
	text := fmt.Sprintf(""+
		"📖 <b>Open</b> \n"+
		"%s \n"+
		"🔣 Symbol: %s \n"+
		"📱 App: %s\n"+
		"👀 Type: %s\n"+
		"💲 Price: %f\n"+
		"🟢 Tp-Price: %f\n"+
		"🔴 Sl-Price: %f\n"+
		"📐 Config Tp/Sl: %f / %f \n"+
		"💳 Volume (USD): %f \n"+
		"⏲️ Time: %s\n",
		sideDisplay, symbol, appName, "Market", price, tp, sl, tpPnl, slPnl, volume, time.Now().Format("2006-01-02 15:04"))
	telegramService.SendMessage(telegramChatId, text, "HTML")

	return info
}

func requestCandles(client MTClient, symbol string, timeframe string, candlesCount int) {

	fmt.Printf("Fetch Candles symbol: %s | timeframe: %s | candlesCount: %d \n", symbol, timeframe, candlesCount)

	cmd := fmt.Sprintf("GET_CANDLES|%s|%s|%d\n", symbol, timeframe, candlesCount)

	fmt.Printf("sending CMD is: %s", cmd)

	err := client.SendCommand(cmd)
	if err != nil {
		log.Println("Write error:", err)
	} else {
		log.Printf("Requested %d candles for %s %s", candlesCount, symbol, timeframe)
	}
}

func updateOrder(client MTClient, ticket int64, stopLoss float64, takeProfit float64) error {

	// UPDATE_ORDER|ticket|sl|tp
	cmd := fmt.Sprintf("UPDATE_ORDER|%d|%0.5f|%0.5f\n", ticket, stopLoss, takeProfit)

	err := client.SendCommand(cmd)
	if err != nil {
		log.Println("place order failed: ", err)
	}

	return nil
}

func inquiryOpenOrders(
	client MTClient,
	repo *database.FileRepository,
) {

	orders := repo.GetOpenOrders()

	for _, order := range orders {

		if order.Ticket <= 0 {
			continue
		}

		cmd := fmt.Sprintf(
			"INQUIRY|%d\n",
			order.Ticket,
		)

		log.Printf(
			"🔍 Inquiry Ticket=%d Symbol=%s",
			order.Ticket,
			order.Symbol,
		)

		if err := client.SendCommand(cmd); err != nil {
			log.Printf(
				"❌ Inquiry failed: %v",
				err,
			)
		}
	}
}

func closeOrder(client MTClient, ticket int64) {
	// CLOSE_ORDER|ticket
	cmd := fmt.Sprintf("CLOSE_ORDER|%d\n", ticket)

	err := client.SendCommand(cmd)
	if err != nil {
		log.Println("❌ close order command failed: ", err)
	} else {
		log.Printf("📤 Sent CLOSE_ORDER command for ticket: %d", ticket)
	}
}

func calculateTPProgress(entryPrice, tpPrice, currentPrice float64) float64 {
	// فاصله کل تا هدف (این مقدار برای BUY مثبت و برای SELL منفی است)
	totalDistance := tpPrice - entryPrice
	if totalDistance == 0 {
		return 0
	}

	// فاصله طی شده از نقطه ورود
	// (اگر در جهت سود باشیم هم‌علامت با totalDistance است، اگر در ضرر باشیم خلاف علامت آن است)
	currentDistance := currentPrice - entryPrice

	// محاسبه درصد پیشرفت
	progress := (currentDistance / totalDistance) * 100.0

	// محدود کردن حداکثر به 100 درصد (اگر قیمت از TP هم رد شد)
	if progress > 100.0 {
		return 100.0
	}

	// محدود کردن حداقل به -100 درصد (اختیاری، برای جلوگیری از اعداد خیلی بزرگ منفی در ضرر سنگین)
	if progress < -100.0 {
		return -100.0
	}

	return progress
}

func riskFree(order OrderResult, buffer float64) (newSl float64) {

	newSl = CalculatePriceAtPercent(order.EntryPrice, order.Tp, 0)

	if order.Side == "BUY" {
		return newSl + buffer
	}

	return newSl - buffer
}

func CalculatePriceAtPercent(entryPrice, tpPrice, percent float64) float64 {
	return entryPrice + (tpPrice-entryPrice)*(percent/100.0)
}

func evaluateStrategy(symbol string, htf []models.Candle, client MTClient, repo *database.FileRepository, lastBalance, tpPnlValue, slPnlValue float64, pendingOrders map[string]database.OrderInfo) {

	lastClosedCandle, isClosed := getLastClosedCandle(htf, "M15")

	isOrderOpen := false
	allTickets := repo.GetAllOrders()

	if len(allTickets) > 0 {

		for _, localOrder := range allTickets {

			if localOrder.Ticket > 0 && localOrder.Status != "CLOSED" {
				isOrderOpen = true
			}
		}
	}

	if isClosed && !isOrderOpen && lastClosedCandle.IsMarubozu() && lastClosedCandle.BodyPercentageIsInRange(0.1, 0.3) {

		signalStr := "NONE"
		signal := indicators.NoneSignal

		if lastClosedCandle.IsGreen() {
			signal = indicators.SellSignal
			signalStr = "SELL"
		} else if lastClosedCandle.IsRed() {
			signal = indicators.BuySignal
			signalStr = "BUY"
		}

		lotRatio := int((lastBalance * 10) / lastClosedCandle.Close)
		maxVolumeUSD := lastClosedCandle.Close * float64(lotRatio)
		maxLots := 0.01 * float64(lotRatio)

		tpPnl := tpPnlValue * float64(lotRatio)
		slPnl := slPnlValue * float64(lotRatio)

		if signal != indicators.NoneSignal {
			var tpPrice float64
			var slPrice float64
			if signal == indicators.BuySignal {
				tpPrice = CalculateTargetPrice(lastClosedCandle.Close, maxVolumeUSD, tpPnl, "XAU", "BUY")
				slPrice = CalculateTargetPrice(lastClosedCandle.Close, maxVolumeUSD, slPnl, "XAU", "SELL")
			} else {
				tpPrice = CalculateTargetPrice(lastClosedCandle.Close, maxVolumeUSD, tpPnl, "XAU", "SELL")
				slPrice = CalculateTargetPrice(lastClosedCandle.Close, maxVolumeUSD, slPnl, "XAU", "BUY")
			}

			pendingOrder := placeOrder(client, symbol, signalStr, maxLots, maxVolumeUSD, lastClosedCandle.Close, tpPrice, slPrice, tpPnl, slPnl)

			rabbit, err := notification.NewRabbit(notification.RabbitConfig{
				URL:   os.Getenv("RABBIT_URL"),
				Queue: os.Getenv("RABBIT_ORDER_QUEUE"),
			})

			err = rabbit.SendPendingOrder(pendingOrder)
			if err != nil {
				log.Fatalf("Failed to send test data: %s", err)
			} else {
				log.Printf("Order sent to rabbit %s queue", os.Getenv("RABBIT_ORDER_QUEUE"))
			}
			defer rabbit.Close()

			key := fmt.Sprintf("%d_%s_%s", pendingOrder.PlacedAt.Unix(), symbol, signalStr)
			pendingOrders[key] = pendingOrder

		} else {
			fmt.Println("⏸️ No valid signal detected based on Walk-Forward logic.")
		}
	}

}

func getLastClosedCandle(candles []models.Candle, timeframe string) (models.Candle, bool) {
	if len(candles) == 0 {
		return models.Candle{}, false
	}

	unixNow := time.Now().Unix()
	tfSeconds := timeframeToSeconds(timeframe)

	// محاسبه زمان باز شدن کندل فعلی به صورت time.Time
	currentCandleOpenUnixMilli := unixNow - (unixNow % tfSeconds)
	currentOpenTime := time.Unix(currentCandleOpenUnixMilli, 0).UTC()

	log.Printf("current: %s",
		time.Unix(currentCandleOpenUnixMilli, 0).UTC().Format("2006-01-02 15:04:05"),
	)

	log.Println(" --- ")

	var lastClosed models.Candle
	found := false

	for _, c := range candles {
		// استفاده از ReadableTime به جای Time
		candleTime := time.Unix(c.Time, 0).UTC()

		// شرط: زمان کندل باید اکیداً قبل از زمان باز شدن کندل فعلی باشد
		if candleTime.Before(currentOpenTime) {
			if !found || candleTime.After(lastClosed.ReadableTime.UTC()) {
				lastClosed = c
				found = true
			}
		}
	}

	if !found {
		return models.Candle{}, found
	}

	return lastClosed, found
}

func requestHistory(client MTClient, count int) {
	cmd := fmt.Sprintf("GET_HISTORY|%d\n", count)
	err := client.SendCommand(cmd)
	if err != nil {
		log.Println("❌ Failed to request history:", err)
	} else {
		log.Printf("📊 Requested last %d closed trades from MT5", count)
	}
}

// تابع تبدیل تایم‌فریم به ثانیه (همانند قبل)
func timeframeToSeconds(tf string) int64 {
	switch strings.ToUpper(tf) {
	case "M1":
		return 60
	case "M5":
		return 5 * 60
	case "M15":
		return 15 * 60
	case "M30":
		return 30 * 60
	case "H1":
		return 60 * 60
	case "H4":
		return 4 * 60 * 60
	case "D1":
		return 24 * 60 * 60
	default:
		return 15 * 60
	}
}

func fmtTS(ts int64) string {
	if ts <= 0 {
		return "-"
	}
	return time.Unix(ts, 0).UTC().Format("2006-01-02 15:04:05")
}

func getEnvFloat(key string, def float64) float64 {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return def
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		log.Fatalf("%s is invalid (%q): %v", key, raw, err)
	}
	return v
}

// isInRange بررسی می‌کند که آیا مقدار value بین دو مقدار min و max قرار دارد یا نه.
// ترتیب min و max اهمیتی ندارد و بازه به صورت شامل مرزها (inclusive) در نظر گرفته می‌شود.
func isInRange(value, bound1, bound2 float64) bool {
	lower := math.Min(bound1, bound2)
	upper := math.Max(bound1, bound2)
	return value >= lower && value <= upper
}
