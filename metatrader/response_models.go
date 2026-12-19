package metatrader

import (
	"bufio"
	"encoding/json"
	"helix/models"
	"log"
	"net"
	"sort"
	"strings"
	"time"
)

type MTClient struct {
	conn   net.Conn
	reader *bufio.Reader
}

type OrderResult struct {
	SUCCESS      bool    `json:"success"`
	Retcode      int     `json:"retcode"`
	Price        float64 `json:"price"`
	Tp           float64 `json:"tp"`
	Sl           float64 `json:"sl"`
	Ticket       int64   `json:"ticket"`
	Balance      float64 `json:"balance"`
	Equity       float64 `json:"equity"`
	Volume       float64 `json:"Volume"`
	EntryPrice   float64 `json:"entry"`
	Comment      string  `json:"comment"`
	Profit       float64 `json:"profit"`
	Side         string  `json:"side"`
	FillPrice    float64 `json:"fill_price"`
	FillTime     int64   `json:"fill_time"`
	ClosePrice   float64 `json:"close_price"`
	CloseTime    int64   `json:"close_time"`
	SpreadPoints float64 `json:"spread_points"`
	SpreadPrice  float64 `json:"spread_price"`
}

type HistoryTrade struct {
	Ticket     int64   `json:"ticket"`
	Symbol     string  `json:"symbol"`
	Type       string  `json:"type"`
	Volume     float64 `json:"volume"`
	OpenPrice  float64 `json:"open_price"`
	ClosePrice float64 `json:"close_price"`
	TP         float64 `json:"tp"`
	SL         float64 `json:"sl"`
	Profit     float64 `json:"profit"`
	Swap       float64 `json:"swap"`
	Commission float64 `json:"commission"`
	OpenTime   int64   `json:"open_time"`
	CloseTime  int64   `json:"close_time"`
	Balance    float64 `json:"balance"`
	Comment    string  `json:"comment"`
	Side       string  `json:"side"`
}

type SocketResult struct {
	Type      string          `json:"type"`
	Timeframe string          `json:"timeframe"`
	Data      json.RawMessage `json:"data"`
}

func NewMT5Client(conn net.Conn) *MTClient {
	return &MTClient{
		conn:   conn,
		reader: bufio.NewReaderSize(conn, 1<<20),
	}
}

func (c *MTClient) SendCommand(cmd string) error {
	_, err := c.conn.Write([]byte(cmd + "\n"))
	return err
}

func (c *MTClient) ReadResponse() (string, error) {
	// timeout 30 ثانیه برای read
	if err := c.conn.SetReadDeadline(time.Now().Add(30 * time.Second)); err != nil {
		return "", err
	}

	line, err := c.reader.ReadString('\n')
	if err != nil {
		// اگر timeout بود، خطای خاصی برنمی‌گردونه فقط err داره
		if netErr, ok := err.(net.Error); ok && netErr.Timeout() {
			return "", nil // timeout معمولی، نه خطای واقعی
		}
		return "", err
	}
	return line, nil
}

func (socketResult SocketResult) fetchDataAsCandle() []models.Candle {

	var candles []models.Candle

	if err := json.Unmarshal(socketResult.Data, &candles); err != nil {
		log.Println("JSON parse error:", err)
		return nil
	}

	// ۱. اصلاح و نرمال‌سازی زمان و ساخت ReadableTime
	for i := range candles {
		t := candles[i].Time

		candles[i].Time = t
		// تبدیل Unix Timestamp به time.Time با منطقه زمانی UTC
		candles[i].ReadableTime = time.Unix(t, 0).UTC()
	}

	// ۲. مرتب‌سازی قطعی کندل‌ها از قدیم به جدید (Ascending Order)
	sort.Slice(candles, func(i, j int) bool {
		return candles[i].Time < candles[j].Time
	})

	return candles
}

func (socketResult SocketResult) fetchDataAsOrder() OrderResult {

	var orderResult OrderResult
	if err := json.Unmarshal(socketResult.Data, &orderResult); err != nil {
		log.Println("JSON parse error:", err)
	}

	return orderResult
}

func (order OrderResult) ParsComment() map[string]string {

	result := make(map[string]string)

	// ۱. جدا کردن بخش‌ها با استفاده از " | "
	parts := strings.Split(order.Comment, " | ")

	for _, part := range parts {
		// ۲. جدا کردن کلید و مقدار با استفاده از اولین ":"
		// از SplitN با مقدار ۲ استفاده می‌کنیم تا اگر خود مقدار شامل ":" بود (مثل ساعت)، خراب نشود
		kv := strings.SplitN(part, ":", 2)

		if len(kv) == 2 {
			key := strings.TrimSpace(kv[0])
			value := strings.TrimSpace(kv[1])
			result[key] = value
		}
	}

	return result
}

func (order *OrderResult) ModifyTPByPercentage(percentageIncrease float64) float64 {
	if order.Tp == 0 {
		return 0
	}

	percentage := percentageIncrease / 100 // تبدیل 10 به 0.10

	comment := order.ParsComment()
	side := comment["TYPE"]

	var newTP float64

	if side == "BUY" {
		// BUY: TP بالاتر میره (سود بیشتر = فاصله بیشتر از Entry)
		newTP = order.Tp * (1 + percentage)
	} else if side == "SELL" {
		// SELL: TP پایین‌تر میره (سود بیشتر = فاصله بیشتر از Entry در جهت منفی)
		newTP = order.Tp * (1 - percentage)
	}

	return newTP
}
