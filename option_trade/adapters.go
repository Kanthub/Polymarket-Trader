package place_order

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"strings"
	"sync"

	ccxt "github.com/ccxt/ccxt/go/v4"
)

var (
	ErrMarketNotSupported = errors.New("market order not supported on this venue")
)

// ExchangeAdapter normalizes the interface for diverse exchanges.
type ExchangeAdapter interface {
	Normalize(ctx context.Context, intent *OrderIntent) error
	CreateOrder(ctx context.Context, intent OrderIntent) (exchangeOrderId string, rawResp string, err error)
	FetchOrder(ctx context.Context, symbol string, orderId string, clientId string) (status string, rawResp string, err error)
	CancelOrder(ctx context.Context, symbol string, orderId string, clientId string) (rawResp string, err error)
}

// ------------------------------------------------------------------
// Base Adapter & Helpers
// ------------------------------------------------------------------

type BaseAdapter struct {
	ex            ccxt.IExchange
	marketsLoaded bool
	mu            sync.Mutex
}

func (b *BaseAdapter) ensureMarkets(ctx context.Context) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.marketsLoaded {
		return
	}
	// LoadMarkets populates the internal sync.Map cache in ccxt instance
	_, err := b.ex.LoadMarkets()
	if err == nil {
		b.marketsLoaded = true
	}
}

func (b *BaseAdapter) getPrecision(symbol string) (pricePrec float64, amountPrec float64) {
	// Default fallback
	pricePrec = 4
	amountPrec = 4

	// Access ccxt cache directly
	val, ok := b.ex.GetMarkets().Load(symbol)
	if !ok {
		return
	}

	// Try to cast to concrete Market struct to access Precision
	m, ok := val.(ccxt.Market)
	if !ok {
		return
	}

	if m.Precision != nil {
		if m.Precision.Price != nil {
			pricePrec = *m.Precision.Price
		}
		if m.Precision.Amount != nil {
			amountPrec = *m.Precision.Amount
		}
	}
	return
}

func (b *BaseAdapter) smartRound(val float64, prec float64) float64 {
	if prec == 0 {
		return val
	}
	if prec < 1 {
		// Tick size mode (e.g. 0.0001 or 0.25)
		return math.Round(val/prec) * prec
	} else {
		// Decimal places mode (e.g. 4)
		pow := math.Pow(10, prec)
		return math.Round(val*pow) / pow
	}
}

func runAsync(ctx context.Context, fn func() (string, string, error)) (string, string, error) {
	ch := make(chan struct {
		id  string
		raw string
		err error
	}, 1)

	go func() {
		id, raw, err := fn()
		ch <- struct {
			id  string
			raw string
			err error
		}{id, raw, err}
	}()

	select {
	case <-ctx.Done():
		// Timeout or Cancelled: we return error but the goroutine might linger if blocked.
		// CCXT-Go client level timeout should be configured externally to prevent leaks.
		return "", "", ctx.Err()
	case res := <-ch:
		return res.id, res.raw, res.err
	}
}

// ------------------------------------------------------------------
// OKX Adapter
// ------------------------------------------------------------------
type OKXAdapter struct {
	BaseAdapter
}

func NewOKXAdapter(ex ccxt.IExchange) *OKXAdapter {
	return &OKXAdapter{BaseAdapter{ex: ex}}
}

func (a *OKXAdapter) Normalize(ctx context.Context, intent *OrderIntent) error {
	if intent.Type == "market" {
		return ErrMarketNotSupported
	}

	a.ensureMarkets(ctx)
	priceP, amtP := a.getPrecision(intent.Symbol)

	intent.Price = a.smartRound(intent.Price, priceP)
	intent.Amount = a.smartRound(intent.Amount, amtP)
	return nil
}

func (a *OKXAdapter) CreateOrder(ctx context.Context, intent OrderIntent) (string, string, error) {
	return runAsync(ctx, func() (string, string, error) {
		params := map[string]interface{}{
			"clOrdId": intent.ClientId,
			"tdMode":  "isolated",
		}
		res, err := a.ex.CreateOrder(intent.Symbol, intent.Type, intent.Side, intent.Amount, ccxt.WithCreateOrderPrice(intent.Price), ccxt.WithCreateOrderParams(params))
		rawResp := dumpJSON(res)
		if err != nil {
			return "", rawResp, classifyError(err)
		}
		if res.Id == nil {
			return "", rawResp, fmt.Errorf("okx returned success but no orderId")
		}
		return *res.Id, rawResp, nil
	})
}

func (a *OKXAdapter) FetchOrder(ctx context.Context, symbol string, orderId string, clientId string) (string, string, error) {
	return runAsync(ctx, func() (string, string, error) {
		res, err := a.ex.FetchOrder(orderId, ccxt.WithFetchOrderSymbol(symbol))
		rawResp := dumpJSON(res)
		if err != nil {
			return "", rawResp, classifyError(err)
		}
		return deriveStatus(&res), rawResp, nil
	})
}

func (a *OKXAdapter) CancelOrder(ctx context.Context, symbol string, orderId string, clientId string) (string, error) {
	_, raw, err := runAsync(ctx, func() (string, string, error) {
		res, err := a.ex.CancelOrder(orderId, ccxt.WithCancelOrderSymbol(symbol))
		rawResp := dumpJSON(res)
		if err != nil {
			return "", rawResp, classifyError(err)
		}
		return "", rawResp, nil
	})
	return raw, err
}

// ------------------------------------------------------------------
// Deribit Adapter
// ------------------------------------------------------------------
type DeribitAdapter struct {
	BaseAdapter
}

func NewDeribitAdapter(ex ccxt.IExchange) *DeribitAdapter {
	return &DeribitAdapter{BaseAdapter{ex: ex}}
}

func (a *DeribitAdapter) Normalize(ctx context.Context, intent *OrderIntent) error {
	a.ensureMarkets(ctx)
	_, amtP := a.getPrecision(intent.Symbol)
	intent.Amount = a.smartRound(intent.Amount, amtP)

	if intent.Type == "market" {
		intent.Price = 0
	} else {
		priceP, _ := a.getPrecision(intent.Symbol)
		intent.Price = a.smartRound(intent.Price, priceP)
	}
	return nil
}

func (a *DeribitAdapter) CreateOrder(ctx context.Context, intent OrderIntent) (string, string, error) {
	return runAsync(ctx, func() (string, string, error) {
		params := map[string]interface{}{"label": intent.ClientId}
		var res ccxt.Order
		var err error
		if intent.Type == "market" {
			res, err = a.ex.CreateOrder(intent.Symbol, intent.Type, intent.Side, intent.Amount, ccxt.WithCreateOrderParams(params))
		} else {
			res, err = a.ex.CreateOrder(intent.Symbol, intent.Type, intent.Side, intent.Amount, ccxt.WithCreateOrderPrice(intent.Price), ccxt.WithCreateOrderParams(params))
		}
		rawResp := dumpJSON(res)
		if err != nil {
			return "", rawResp, classifyError(err)
		}
		if res.Id == nil {
			return "", rawResp, fmt.Errorf("deribit returned success but no orderId")
		}
		return *res.Id, rawResp, nil
	})
}

func (a *DeribitAdapter) FetchOrder(ctx context.Context, symbol string, orderId string, clientId string) (string, string, error) {
	return runAsync(ctx, func() (string, string, error) {
		res, err := a.ex.FetchOrder(orderId, ccxt.WithFetchOrderSymbol(symbol))
		rawResp := dumpJSON(res)
		if err != nil {
			return "", rawResp, classifyError(err)
		}
		return deriveStatus(&res), rawResp, nil
	})
}

func (a *DeribitAdapter) CancelOrder(ctx context.Context, symbol string, orderId string, clientId string) (string, error) {
	_, raw, err := runAsync(ctx, func() (string, string, error) {
		res, err := a.ex.CancelOrder(orderId, ccxt.WithCancelOrderSymbol(symbol))
		rawResp := dumpJSON(res)
		if err != nil {
			return "", rawResp, classifyError(err)
		}
		return "", rawResp, nil
	})
	return raw, err
}

// ------------------------------------------------------------------
// Bybit Adapter
// ------------------------------------------------------------------
type BybitAdapter struct {
	BaseAdapter
}

func NewBybitAdapter(ex ccxt.IExchange) *BybitAdapter {
	return &BybitAdapter{BaseAdapter{ex: ex}}
}

func (a *BybitAdapter) Normalize(ctx context.Context, intent *OrderIntent) error {
	a.ensureMarkets(ctx)
	_, amtP := a.getPrecision(intent.Symbol)
	intent.Amount = a.smartRound(intent.Amount, amtP)

	if intent.Type == "market" {
		intent.Price = 0
	} else {
		priceP, _ := a.getPrecision(intent.Symbol)
		intent.Price = a.smartRound(intent.Price, priceP)
	}
	return nil
}

func (a *BybitAdapter) CreateOrder(ctx context.Context, intent OrderIntent) (string, string, error) {
	return runAsync(ctx, func() (string, string, error) {
		params := map[string]interface{}{"orderLinkId": intent.ClientId}
		var res ccxt.Order
		var err error
		if intent.Type == "market" {
			res, err = a.ex.CreateOrder(intent.Symbol, intent.Type, intent.Side, intent.Amount, ccxt.WithCreateOrderParams(params))
		} else {
			res, err = a.ex.CreateOrder(intent.Symbol, intent.Type, intent.Side, intent.Amount, ccxt.WithCreateOrderPrice(intent.Price), ccxt.WithCreateOrderParams(params))
		}
		rawResp := dumpJSON(res)
		if err != nil {
			return "", rawResp, classifyError(err)
		}
		if res.Id == nil {
			return "", rawResp, fmt.Errorf("bybit returned success but no orderId")
		}
		return *res.Id, rawResp, nil
	})
}

func (a *BybitAdapter) FetchOrder(ctx context.Context, symbol string, orderId string, clientId string) (string, string, error) {
	return runAsync(ctx, func() (string, string, error) {
		res, err := a.ex.FetchOrder(orderId, ccxt.WithFetchOrderSymbol(symbol))
		rawResp := dumpJSON(res)
		if err != nil {
			return "", rawResp, classifyError(err)
		}
		return deriveStatus(&res), rawResp, nil
	})
}

func (a *BybitAdapter) CancelOrder(ctx context.Context, symbol string, orderId string, clientId string) (string, error) {
	_, raw, err := runAsync(ctx, func() (string, string, error) {
		res, err := a.ex.CancelOrder(orderId, ccxt.WithCancelOrderSymbol(symbol))
		rawResp := dumpJSON(res)
		if err != nil {
			return "", rawResp, classifyError(err)
		}
		return "", rawResp, nil
	})
	return raw, err
}

// ------------------------------------------------------------------
// Binance Adapter
// ------------------------------------------------------------------
type BinanceAdapter struct {
	BaseAdapter
}

func NewBinanceAdapter(ex ccxt.IExchange) *BinanceAdapter {
	return &BinanceAdapter{BaseAdapter{ex: ex}}
}

func (a *BinanceAdapter) Normalize(ctx context.Context, intent *OrderIntent) error {
	a.ensureMarkets(ctx)
	_, amtP := a.getPrecision(intent.Symbol)
	intent.Amount = a.smartRound(intent.Amount, amtP)

	if intent.Type == "market" {
		intent.Price = 0
	} else {
		priceP, _ := a.getPrecision(intent.Symbol)
		intent.Price = a.smartRound(intent.Price, priceP)
	}
	return nil
}

func (a *BinanceAdapter) CreateOrder(ctx context.Context, intent OrderIntent) (string, string, error) {
	return runAsync(ctx, func() (string, string, error) {
		params := map[string]interface{}{"newClientOrderId": intent.ClientId}
		var res ccxt.Order
		var err error
		if intent.Type == "market" {
			res, err = a.ex.CreateOrder(intent.Symbol, intent.Type, intent.Side, intent.Amount, ccxt.WithCreateOrderParams(params))
		} else {
			res, err = a.ex.CreateOrder(intent.Symbol, intent.Type, intent.Side, intent.Amount, ccxt.WithCreateOrderPrice(intent.Price), ccxt.WithCreateOrderParams(params))
		}
		rawResp := dumpJSON(res)
		if err != nil {
			return "", rawResp, classifyError(err)
		}
		if res.Id == nil {
			return "", rawResp, fmt.Errorf("binance returned success but no orderId")
		}
		return *res.Id, rawResp, nil
	})
}

func (a *BinanceAdapter) FetchOrder(ctx context.Context, symbol string, orderId string, clientId string) (string, string, error) {
	return runAsync(ctx, func() (string, string, error) {
		res, err := a.ex.FetchOrder(orderId, ccxt.WithFetchOrderSymbol(symbol))
		rawResp := dumpJSON(res)
		if err != nil {
			return "", rawResp, classifyError(err)
		}
		return deriveStatus(&res), rawResp, nil
	})
}

func (a *BinanceAdapter) CancelOrder(ctx context.Context, symbol string, orderId string, clientId string) (string, error) {
	_, raw, err := runAsync(ctx, func() (string, string, error) {
		res, err := a.ex.CancelOrder(orderId, ccxt.WithCancelOrderSymbol(symbol))
		rawResp := dumpJSON(res)
		if err != nil {
			return "", rawResp, classifyError(err)
		}
		return "", rawResp, nil
	})
	return raw, err
}

// ------------------------------------------------------------------
// Helpers
// ------------------------------------------------------------------

func deriveStatus(o *ccxt.Order) string {
	if o == nil {
		return OrderStatusUnknown
	}

	// Check Status Field first
	status := ""
	if o.Status != nil {
		status = *o.Status
	}

	filled := 0.0
	// remaining := 0.0
	if o.Filled != nil {
		filled = *o.Filled
	}

	// Logic Fix: status "closed"
	if status == "closed" {
		if filled == 0 {
			// Closed but nothing filled -> Canceled (or Expired/Rejected)
			// This is a reasonable assumption for options if not explicity expired.
			return OrderStatusCanceled
		}
		return OrderStatusFilled
	}

	if status == "open" {
		if filled > 0 {
			return OrderStatusPartial
		}
		return OrderStatusOpen
	}

	switch status {
	case "canceled":
		return OrderStatusCanceled
	case "rejected":
		return OrderStatusRejected
	case "expired":
		return OrderStatusCanceled
	default:
		// Logic Fix: Passthrough unknown status (e.g. "expired") instead of defaulting to Unknown
		if status != "" {
			return status
		}
		return OrderStatusUnknown
	}
}

func dumpJSON(v interface{}) string {
	if v == nil {
		return ""
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func classifyError(err error) error {
	if err == nil {
		return nil
	}

	var netErr net.Error
	if errors.As(err, &netErr) && (netErr.Timeout() || netErr.Temporary()) {
		return fmt.Errorf("network_error: %w", err)
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "timeout") || strings.Contains(msg, "eof") || strings.Contains(msg, "context deadline exceeded") || strings.Contains(msg, "connection refused") {
		return fmt.Errorf("network_error: %w", err)
	}

	if strings.Contains(msg, "insufficient") || strings.Contains(msg, "invalid") || strings.Contains(msg, "bad symbol") || strings.Contains(msg, "margin") {
		return fmt.Errorf("logic_error: %w", err)
	}

	return err
}
