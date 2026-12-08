package main

import (
	"fmt"
	"helix/exchange"
	"helix/indicators"
	"log"
	"sort"
)

func main() {

	//db := database.MongoConnect()
	//candlesRepo := database.NewCandleRepository(&db)

	symbol := "XAUTUSDT"
	timeframe := "1h"
	startTime := "2026-12-01"
	endTime := "2026-12-09"

	log.Println("Fetching Candles...")
	candles, err := exchange.GetAllCandlesByDateString(symbol, timeframe, startTime, endTime)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("%d candles fetched...\n", len(candles))

	var allResults []indicators.OptimizationResult

	log.Print("Executing Backtests...")
	for tp := 0.1; tp <= 10.00; tp += 0.05 {
		// حلقه برای SL از 0.01 تا 2.00 با فاصله 0.05
		for sl := 0.1; sl <= 5.00; sl += 0.05 {
			// اگه SL کمتر از TP باشه، skip کن (منطقی نیست)
			if sl <= tp {
				continue
			}

			// محاسبه برای این جفت TP/SL
			optimizedResults := indicators.OptimizeUTBot(candles, tp, sl)

			// اگه نتیجه‌ای بود، ذخیره کن
			if len(optimizedResults) > 0 {
				for _, result := range optimizedResults {
					allResults = append(allResults, indicators.OptimizationResult{
						SigATR:     result.ATR,
						SigSens:    result.Sensitivity,
						TPPercent:  tp,
						SLPercent:  sl,
						TotalGain:  result.TotalGain,
						TradeCount: result.TradeCount,
						WinRate:    result.WinRate,
					})
				}
			}
		}
	}

	sort.Slice(allResults, func(i, j int) bool {
		scoreI := allResults[i].WinRate*0.6 + allResults[i].TotalGain*0.4
		scoreJ := allResults[j].WinRate*0.6 + allResults[j].TotalGain*0.4

		//scoreI := allResults[i].TotalGain
		//scoreJ := allResults[j].TotalGain
		return scoreI > scoreJ
	})

	// ⬇️ ایجاد فایل اکسل
	/*f := excelize.NewFile()
	defer f.Close()

	// ⬇️ ایجاد sheet و header
	sheetName := "Optimization Results"
	f.SetSheetName("Sheet1", sheetName)

	headers := []string{"Rank", "TP%", "SL%", "WinRate%", "Gain%", "Trades", "ATR", "Sensitivity"}
	f.SetSheetRow(sheetName, "A1", &headers)

	// ⬇️ نوشتن تمام نتایج
	for i, r := range allResults {
		rowNum := i + 2 // شروع از ردیف ۲ (ردیف ۱ header است)
		cellRef := fmt.Sprintf("A%d", rowNum)
		row := []interface{}{
			i + 1,
			fmt.Sprintf("%.2f", r.TPPercent),
			fmt.Sprintf("%.2f", r.SLPercent),
			fmt.Sprintf("%.2f", r.WinRate),
			fmt.Sprintf("%.2f", r.TotalGain),
			r.TradeCount,
			r.SigATR,
			fmt.Sprintf("%.2f", r.SigSens),
		}
		f.SetSheetRow(sheetName, cellRef, &row)
	}

	// ⬇️ تنظیم عرض ستون‌ها
	f.SetColWidth(sheetName, "A", "H", 15)

	// ⬇️ ذخیره فایل
	outputFile := fmt.Sprintf("%s.xlsx", startTime)
	if err := f.SaveAs(outputFile); err != nil {
		log.Fatalf("Error saving Excel: %v", err)
	}

	log.Fatalln("Excel Generated")*/

	fmt.Println("\n=== TOP 10 CONFIGURATIONS ===")
	fmt.Printf("%-5s | %-8s | %-8s | %-10s | %-10s | %-8s | %s | %s\n",
		"Rank", "TP%", "SL%", "WinRate%", "Gain%", "Trades", "Atr", "Sens")
	fmt.Println("--------------------------------------------------------------")

	topN := 10
	if len(allResults) < topN {
		topN = len(allResults)
	}

	for i := 0; i < topN; i++ {
		r := allResults[i]
		fmt.Printf("%-5d | %-8.2f | %-8.2f | %-10.2f | %-10.2f | %-8d | %d | %.2f\n",
			i+1, r.TPPercent, r.SLPercent, r.WinRate, r.TotalGain, r.TradeCount, r.SigATR, r.SigSens)
	}

	// اگه خواستی همه نتایج رو ببینی
	fmt.Printf("\nTotal configurations tested: %d\n", len(allResults))

	/*newCandles, err := exchange.GetAllCandlesByDateString(symbol, timeframe, "2026-11-21", "2026-12-09")
	if err != nil {
		log.Fatal(err)
	}*/

	details := indicators.BacktestUTBotDetail(candles, 4, 30, 0.35, 2.90)
	log.Printf("Trades count: %d\n", len(details.Trades))
	for _, t := range details.Trades {
		duration := t.ExitTime.Sub(t.EntryTime)
		fmt.Printf("%s | %s → %s (%s) | Entry: %.2f | Exit: %.2f | %s | %.2f%%\n",
			t.TradeType,
			t.EntryTime.Format("2006-01-02 15:04"),
			t.ExitTime.Format("2006-01-02 15:04"),
			duration,
			t.EntryPrice, t.ExitPrice,
			t.ExitReason, t.GainPercent)
	}
}
