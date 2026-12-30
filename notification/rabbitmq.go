package notification

import (
	"context"
	"encoding/json"
	"fmt"
	"helix/database"
	"os"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

type RabbitConfig struct {
	URL   string // amqp://user:pass@host:5672/
	Queue string // مثلا notifications
}

type Rabbit struct {
	cfg  RabbitConfig
	conn *amqp.Connection
	ch   *amqp.Channel
}

type HistoryTradesData struct {
	Type          string         `json:"type" bson:"type"`
	Version       int            `json:"version" bson:"version"`
	HistoryTrades []HistoryTrade `json:"data" bson:"historyTrades"`
}

type OrderData struct {
	Type    string `json:"type" bson:"type"`
	Version int    `json:"version" bson:"version"`
	BotName string `json:"botName" bson:"botName"`
	Order   Order  `json:"order" bson:"order"`
}

type Order struct {
	Symbol   string  `json:"symbol" bson:"symbol"`
	Price    float64 `json:"price" bson:"price"`
	Tp       float64 `json:"tp" bson:"tp"`
	Sl       float64 `json:"sl" bson:"sl"`
	OpenTime int64   `json:"openTime" bson:"openTime"`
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
}

// NewRabbit اتصال می‌گیرد و queue را declare می‌کند.
func NewRabbit(cfg RabbitConfig) (*Rabbit, error) {
	conn, err := amqp.Dial(cfg.URL)
	if err != nil {
		return nil, fmt.Errorf("dial: %w", err)
	}
	ch, err := conn.Channel()
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("channel: %w", err)
	}
	// durable=true, autoDelete=false, exclusive=false, noWait=false
	if _, err := ch.QueueDeclare(cfg.Queue, true, false, false, false, nil); err != nil {
		conn.Close()
		return nil, fmt.Errorf("queue: %w", err)
	}
	return &Rabbit{cfg: cfg, conn: conn, ch: ch}, nil
}

// SendTest یک پیام تستی به queue می‌فرستد.
func (r *Rabbit) SendTest() error {
	body := fmt.Sprintf("hello from go at %s", time.Now().Format(time.RFC3339))
	return r.Send([]byte(body), "text/plain")
}

func (r *Rabbit) SendHistoryTrades(history []HistoryTrade) error {
	data := HistoryTradesData{
		Type:          "history_trades",
		Version:       1,
		HistoryTrades: history,
	}

	body, err := json.Marshal(data)
	if err != nil {
		return err
	}
	return r.Send(body, "application/json")
}

func (r *Rabbit) SendPendingOrder(pendingOrder database.OrderInfo) error {
	data := OrderData{
		Type:    "order",
		BotName: os.Getenv("APP_NAME"),
		Version: 1,
		Order: Order{
			Symbol:   pendingOrder.Symbol,
			Price:    pendingOrder.RequestedPrice,
			Tp:       pendingOrder.RequestedTP,
			Sl:       pendingOrder.RequestedSL,
			OpenTime: pendingOrder.PlacedAt.Unix(),
		},
	}

	body, err := json.Marshal(data)
	if err != nil {
		return err
	}
	return r.Send(body, "application/json")
}

// Send بدنه را مستقیم به queue می‌فرستد.
func (r *Rabbit) Send(body []byte, contentType string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	return r.ch.PublishWithContext(ctx,
		"",          // default exchange
		r.cfg.Queue, // routing key = اسم queue
		false, false,
		amqp.Publishing{
			ContentType:  contentType,
			DeliveryMode: amqp.Persistent,
			Body:         body,
		})
}

// Close اتصال را می‌بندد.
func (r *Rabbit) Close() error {
	if r.ch != nil {
		r.ch.Close()
	}
	if r.conn != nil {
		return r.conn.Close()
	}
	return nil
}
