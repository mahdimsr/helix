package indicators

import (
	"helix/models"
	"math"
	"sort"
)

func BacktestUTBot(candles []models.Candle, sensitivity float64, atrPeriod int) []models.Trade {
	n := len(candles)
	if n == 0 {
		return nil
	}

	// ✅ مرتب‌سازی کندل‌ها بر اساس زمان (از قدیمی به جدید)
	sort.Slice(candles, func(i, j int) bool {
		return candles[i].Time < candles[j].Time
	})

	trs := make([]float64, n)
	atrs := make([]float64, n)
	var prevStop float64

	var trades []models.Trade
	var currentTrade *models.Trade

	// آلفا برای محاسبه RMA
	alpha := 1.0 / float64(atrPeriod)
	sum := 0.0

	for i := 0; i < n; i++ {
		// --- 1. استخراج قیمت‌های کندل فعلی ---
		high := candles[i].High
		low := candles[i].Low
		closePrice := candles[i].Close
		time := candles[i].Time

		// --- 2. آپدیت مقادیر Runup و Risk برای ترید باز فعلی ---
		if currentTrade != nil {
			if currentTrade.Type == "Long" {
				if high > currentTrade.RunupPrice {
					currentTrade.RunupPrice = high
					currentTrade.RunupTime = time
					currentTrade.RunupPercent = ((high - currentTrade.OpenPrice) / currentTrade.OpenPrice) * 100
					currentTrade.RunupDuration = time - currentTrade.OpenTime
				}
				if low < currentTrade.RiskPrice {
					currentTrade.RiskPrice = low
					currentTrade.RiskTime = time
					currentTrade.RiskPercent = ((low - currentTrade.OpenPrice) / currentTrade.OpenPrice) * 100
					currentTrade.RiskDuration = time - currentTrade.OpenTime
				}
			} else { // Short
				if low < currentTrade.RunupPrice {
					currentTrade.RunupPrice = low
					currentTrade.RunupTime = time
					currentTrade.RunupPercent = ((currentTrade.OpenPrice - low) / currentTrade.OpenPrice) * 100
					currentTrade.RunupDuration = time - currentTrade.OpenTime
				}
				if high > currentTrade.RiskPrice {
					currentTrade.RiskPrice = high
					currentTrade.RiskTime = time
					currentTrade.RiskPercent = ((currentTrade.OpenPrice - high) / currentTrade.OpenPrice) * 100
					currentTrade.RiskDuration = time - currentTrade.OpenTime
				}
			}
		}

		// --- 3. محاسبات اندیکاتور UT Bot ---
		if i == 0 {
			trs[i] = high - low
			sum += trs[i]
			atrs[i] = sum
			prevStop = closePrice
			continue
		}

		prevClose := candles[i-1].Close
		trs[i] = math.Max(high-low, math.Max(math.Abs(high-prevClose), math.Abs(low-prevClose)))

		if i < atrPeriod {
			sum += trs[i]
			atrs[i] = sum / float64(i+1)
		} else {
			atrs[i] = alpha*trs[i] + (1.0-alpha)*atrs[i-1]
		}

		nLoss := sensitivity * atrs[i]
		var stop float64

		if prevClose > prevStop && closePrice > prevStop {
			stop = math.Max(prevStop, closePrice-nLoss)
		} else if prevClose < prevStop && closePrice < prevStop {
			stop = math.Min(prevStop, closePrice+nLoss)
		} else if closePrice > prevStop {
			stop = closePrice - nLoss
		} else {
			stop = closePrice + nLoss
		}

		above := prevClose <= prevStop && closePrice > stop
		below := prevStop <= prevClose && stop > closePrice

		buySignal := closePrice > stop && above
		sellSignal := closePrice < stop && below

		prevStop = stop

		// --- 4. منطق باز و بسته کردن معاملات ---
		if buySignal {
			if currentTrade != nil && currentTrade.Type == "Short" {
				currentTrade.ClosePrice = closePrice
				currentTrade.CloseTime = time
				currentTrade.Duration = time - currentTrade.OpenTime
				trades = append(trades, *currentTrade)
				currentTrade = nil
			}
			if currentTrade == nil {
				currentTrade = &models.Trade{
					Type:        "Long",
					OpenPrice:   closePrice,
					OpenTime:    time,
					RunupPrice:  closePrice,
					RiskPrice:   closePrice,
					ATR:         atrPeriod,
					Sensitivity: sensitivity,
				}
			}
		}

		if sellSignal {
			if currentTrade != nil && currentTrade.Type == "Long" {
				currentTrade.ClosePrice = closePrice
				currentTrade.CloseTime = time
				currentTrade.Duration = time - currentTrade.OpenTime
				trades = append(trades, *currentTrade)
				currentTrade = nil
			}
			if currentTrade == nil {
				currentTrade = &models.Trade{
					Type:        "Short",
					OpenPrice:   closePrice,
					OpenTime:    time,
					RunupPrice:  closePrice,
					RiskPrice:   closePrice,
					ATR:         atrPeriod,
					Sensitivity: sensitivity,
				}
			}
		}
	}

	// بستن آخرین ترید
	if currentTrade != nil {
		lastCandle := candles[n-1]
		currentTrade.ClosePrice = lastCandle.Close
		currentTrade.CloseTime = lastCandle.Time
		currentTrade.Duration = lastCandle.Time - currentTrade.OpenTime
		trades = append(trades, *currentTrade)
	}

	return trades
}

func GetLatestUTBotSignal(candles []models.Candle, sensitivity float64, atrPeriod int) Signal {
	n := len(candles)
	if n == 0 {
		return NoneSignal
	}

	var prevStop float64
	var prevATR float64
	sum := 0.0
	alpha := 1.0 / float64(atrPeriod)

	lastSignal := NoneSignal

	// حلقه روی تمام کندل‌های پاس داده شده برای شکل‌گیری مقادیر RMA و Stop
	for i := 0; i < n; i++ {
		high := candles[i].High
		low := candles[i].Low
		closePrice := candles[i].Close

		var tr float64
		var currentATR float64

		// --- 1. محاسبات ATR ---
		if i == 0 {
			tr = high - low
			sum += tr
			currentATR = sum
			prevStop = closePrice
			prevATR = currentATR
			continue
		}

		prevClose := candles[i-1].Close
		tr = math.Max(high-low, math.Max(math.Abs(high-prevClose), math.Abs(low-prevClose)))

		if i < atrPeriod {
			sum += tr
			currentATR = sum / float64(i+1)
		} else {
			// محاسبه RMA
			currentATR = alpha*tr + (1.0-alpha)*prevATR
		}

		// --- 2. محاسبه Stop ---
		nLoss := sensitivity * currentATR
		var stop float64

		if prevClose > prevStop && closePrice > prevStop {
			stop = math.Max(prevStop, closePrice-nLoss)
		} else if prevClose < prevStop && closePrice < prevStop {
			stop = math.Min(prevStop, closePrice+nLoss)
		} else if closePrice > prevStop {
			stop = closePrice - nLoss
		} else {
			stop = closePrice + nLoss
		}

		// --- 3. بررسی شرایط سیگنال ---
		above := prevClose <= prevStop && closePrice > stop
		below := prevStop <= prevClose && stop > closePrice

		buySignal := closePrice > stop && above
		sellSignal := closePrice < stop && below

		// اگر در آخرین کندلِ آرایه هستیم، وضعیت سیگنال را ذخیره کن
		// نکته: اگر می‌خواهید کندل ماقبل آخر را چک کنید، شرط را به i == n-2 تغییر دهید
		if i == n-1 {
			if buySignal {
				lastSignal = BuySignal
			} else if sellSignal {
				lastSignal = SellSignal
			} else {
				lastSignal = NoneSignal
			}
		}

		// آپدیت متغیرها برای کندل بعدی
		prevStop = stop
		prevATR = currentATR
	}

	return lastSignal
}
