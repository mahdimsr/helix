package database

import (
	"encoding/json"
	"log"
	"os"
	"sync"
	"time"
)

type FileRepository struct {
	filePath string
	orders   map[int64]OrderInfo
	mu       sync.RWMutex
}

type OrderStatus string

const (
	OrderStatusOpen    OrderStatus = "OPEN"
	OrderStatusClosed  OrderStatus = "CLOSED"
	OrderStatusUnknown OrderStatus = "UNKNOWN"
)

type OrderInfo struct {
	Ticket          int64     `json:"ticket"`
	Symbol          string    `json:"symbol"`
	Side            string    `json:"side"`
	RequestedPrice  float64   `json:"requested_price"`
	RequestedTP     float64   `json:"requested_tp"`
	RequestedSL     float64   `json:"requested_sl"`
	RequestedLot    float64   `json:"requested_lot"`
	RequestedVolume float64   `json:"requested_volume"`
	TPPnl           float64   `json:"tp_pnl"`
	SLPnl           float64   `json:"sl_pnl"`
	PlacedAt        time.Time `json:"placed_at"`
	// Order lifecycle
	Status          OrderStatus `json:"status"`
	ExecutedPrice   float64     `json:"executed_price"`
	ClosedAt        *time.Time  `json:"closed_at,omitempty"`
	ClosePrice      float64     `json:"close_price"`
	CloseReason     string      `json:"close_reason"`
	Profit          float64     `json:"profit"`
	CloseProcessed  bool        `json:"close_processed"`
	CloseNotifiedAt *time.Time  `json:"close_notified_at,omitempty"`
}

func NewFileRepository(filePath string) (*FileRepository, error) {
	repo := &FileRepository{
		filePath: filePath,
		orders:   make(map[int64]OrderInfo),
	}

	if _, err := os.Stat(filePath); err == nil {
		if err := repo.loadFromFile(); err != nil {
			return nil, err
		}
		log.Printf("✅ Loaded %d orders from %s", len(repo.orders), filePath)
	} else {
		if err := repo.saveToFile(); err != nil {
			return nil, err
		}
		log.Printf("📁 Created new orders file: %s", filePath)
	}

	return repo, nil
}

// SaveTicket برای سازگاری با کد قدیمی (فقط ticket ذخیره می‌کند)
func (r *FileRepository) SaveTicket(ticket int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if _, exists := r.orders[ticket]; exists {
		log.Printf("⚠️ Ticket %d already exists, skipping", ticket)
		return nil
	}

	// اگر اطلاعات کامل نداری، یک OrderInfo ناقص بساز
	r.orders[ticket] = OrderInfo{Ticket: ticket}
	log.Printf("💾 Saved ticket %d (total: %d)", ticket, len(r.orders))

	return r.saveToFile()
}

// SaveOrder ذخیره اطلاعات کامل سفارش
func (r *FileRepository) SaveOrder(order OrderInfo) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.orders[order.Ticket] = order
	log.Printf("💾 Saved order %d %s (total: %d)", order.Ticket, order.Side, len(r.orders))
	return r.saveToFile()
}

func (r *FileRepository) GetOrder(ticket int64) (OrderInfo, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	order, exists := r.orders[ticket]
	return order, exists
}

func (r *FileRepository) GetAllTickets() []int64 {
	r.mu.RLock()
	defer r.mu.RUnlock()

	tickets := make([]int64, 0, len(r.orders))
	for ticket := range r.orders {
		tickets = append(tickets, ticket)
	}
	return tickets
}

func (r *FileRepository) GetAllOrders() []OrderInfo {
	r.mu.RLock()
	defer r.mu.RUnlock()

	orders := make([]OrderInfo, 0, len(r.orders))
	for _, orderInfo := range r.orders {
		orders = append(orders, orderInfo)
	}
	return orders
}

func (r *FileRepository) RemoveTicket(ticket int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if _, exists := r.orders[ticket]; !exists {
		log.Printf("⚠️ Ticket %d not found for removal", ticket)
		return nil
	}

	delete(r.orders, ticket)
	log.Printf("🗑️ Removed ticket %d (remaining: %d)", ticket, len(r.orders))

	return r.saveToFile()
}

func (r *FileRepository) Exists(ticket int64) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	_, exists := r.orders[ticket]
	return exists
}

func (r *FileRepository) Count() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.orders)
}

func (r *FileRepository) loadFromFile() error {
	data, err := os.ReadFile(r.filePath)
	if err != nil {
		return err
	}

	if len(data) == 0 {
		r.orders = make(map[int64]OrderInfo)
		return nil
	}

	// سعی کن به‌عنوان map بخوانی (فرمت جدید)
	err = json.Unmarshal(data, &r.orders)
	if err == nil {
		return nil
	}

	// اگر شکست خورد، احتمالاً فرمت قدیمی است (array)
	var oldTickets []int64
	err = json.Unmarshal(data, &oldTickets)
	if err != nil {
		return err
	}

	// تبدیل فرمت قدیمی به جدید
	log.Printf("🔄 Migrating %d tickets from old format to new format", len(oldTickets))
	r.orders = make(map[int64]OrderInfo)
	for _, ticket := range oldTickets {
		r.orders[ticket] = OrderInfo{Ticket: ticket}
	}

	// ذخیره به فرمت جدید
	return r.saveToFile()
}

func (r *FileRepository) saveToFile() error {
	data, err := json.MarshalIndent(r.orders, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(r.filePath, data, 0644)
}

func (r *FileRepository) UpdateOrderPartial(ticket int64, updateFn func(*OrderInfo)) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	order, exists := r.orders[ticket]
	if !exists {
		log.Printf("❌ Ticket %d not found for update", ticket)
		return nil
	}

	// تابع رو روی order اعمال کن
	updateFn(&order)

	r.orders[ticket] = order
	log.Printf("✏️ Updated order %d", ticket)

	return r.saveToFile()
}

func (r *FileRepository) GetOpenOrders() []OrderInfo {

	orders := r.GetAllOrders()

	result := make([]OrderInfo, 0)

	for _, order := range orders {

		if order.Status == OrderStatusOpen {
			result = append(result, order)
		}
	}

	return result
}
