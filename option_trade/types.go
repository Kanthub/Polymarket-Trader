package place_order

import (
	"time"
)

// Order Status Constants
const (
	OrderStatusNew       = "new"       // Initial state before sending to exchange
	OrderStatusSubmitted = "submitted" // Sent to exchange, waiting for response or ack
	OrderStatusOpen      = "open"      // Confirmed open on exchange
	OrderStatusPartial   = "partial"   // Partially filled
	OrderStatusFilled    = "filled"    // Fully filled
	OrderStatusCanceled  = "canceled"  // Canceled
	OrderStatusRejected  = "rejected"  // Rejected by exchange (logic error, balance, etc)
	OrderStatusExpired   = "expired"   // Expired (e.g. TIF or Option expiry)
	OrderStatusUnknown   = "unknown"   // Network error or indefinite state, requires reconciliation
)

// Venue Constants
const (
	VenueOKX     = "okx"
	VenueDeribit = "deribit"
	VenueBybit   = "bybit"
	VenueBinance = "binance"
)

// OrderIntent represents the user's request to place an order.
type OrderIntent struct {
	Venue    string
	Symbol   string
	Side     string // "buy" or "sell"
	Type     string // "limit" or "market"
	Amount   float64
	Price    float64 // Ignored if Type == "market" (unless emulating IOC)
	ClientId string  // Unique Idempotency Key
}

// OrderRecord represents the persistent state of an order.
type OrderRecord struct {
	ClientId        string
	ExchangeOrderId string
	Venue           string
	Symbol          string
	Side            string
	Type            string
	Amount          float64
	Price           float64
	Status          string
	LastError       string // Detailed error message if any
	RawRequest      string // JSON or string dump of the request
	RawResponse     string // JSON or string dump of the response
	CreatedAt       time.Time
	UpdatedAt       time.Time
}
