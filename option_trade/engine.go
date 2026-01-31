package place_order

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

// ExecutionEngine controls the order lifecycle.
type ExecutionEngine struct {
	repo     OrderRepository
	adapters map[string]ExchangeAdapter
}

// Result allows aligning outputs with inputs for Batch operations.
type PlaceOrderResult struct {
	ClientId string
	Record   *OrderRecord
	Err      error
}

func NewExecutionEngine(repo OrderRepository, adapters map[string]ExchangeAdapter) *ExecutionEngine {
	return &ExecutionEngine{
		repo:     repo,
		adapters: adapters,
	}
}

// Normalize applies rules to the intent before processing.
func (e *ExecutionEngine) Normalize(ctx context.Context, intent *OrderIntent) error {
	// Rule 1: Generate ClientId if missing
	if intent.ClientId == "" {
		// Use UUID but strip dashes to ensure compatibility with exchanges that disallow special chars (e.g. OKX)
		intent.ClientId = strings.ReplaceAll(uuid.New().String(), "-", "")
	}

	// Rule 2: Delegate exchange-specific normalization (Precision, Market Support)
	adapter, ok := e.adapters[intent.Venue]
	if !ok {
		return fmt.Errorf("unknown venue: %s", intent.Venue)
	}

	if err := adapter.Normalize(ctx, intent); err != nil {
		return err // Propagate ErrMarketNotSupported or others
	}

	return nil
}

// PlaceOrder executes a single order with full lifecycle management.
func (e *ExecutionEngine) PlaceOrder(ctx context.Context, intent OrderIntent) (*OrderRecord, error) {
	// 1. Normalize
	// We capture error but allow ErrMarketNotSupported to proceed to Persistence
	normErr := e.Normalize(ctx, &intent)
	if normErr != nil && !errors.Is(normErr, ErrMarketNotSupported) {
		return nil, normErr
	}

	// 2. Idempotency Check (SaveOrGet)
	record, existed, err := e.repo.SaveOrGet(ctx, intent)
	if err != nil {
		return nil, fmt.Errorf("repo error: %w", err)
	}

	// If Normalization failed with a persistent rejection reason (MarketNotSupported)
	if normErr != nil {
		if !existed {
			e.failLocal(ctx, record, OrderStatusRejected, normErr.Error())
		}
		return record, normErr
	}

	if existed {
		// Rule: If exists, return immediately. DO NOT re-execute.
		return record, nil
	}

	// 3. Execution Phase
	adapter, ok := e.adapters[intent.Venue]
	if !ok {
		// Mark as rejected immediately if venue invalid
		e.failLocal(ctx, record, OrderStatusRejected, fmt.Sprintf("unknown venue: %s", intent.Venue))
		return record, fmt.Errorf("unknown venue: %s", intent.Venue)
	}

	// Call Adapter
	ctxExec, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	exId, rawResp, err := adapter.CreateOrder(ctxExec, intent)

	// 4. Update Result
	if err != nil {
		// Error Classifier logic
		status := OrderStatusUnknown // Default to unknown (safest)

		if errors.Is(err, ErrMarketNotSupported) {
			status = OrderStatusRejected
		} else if strings.Contains(err.Error(), "logic_error") {
			status = OrderStatusRejected
		} else if strings.Contains(err.Error(), "rejected") {
			status = OrderStatusRejected
		}

		record.Status = status
		record.LastError = err.Error()
		record.RawResponse = rawResp

		_ = e.repo.Update(ctx, record)
		return record, err
	}

	// Success case
	record.Status = OrderStatusSubmitted // Or Open, Use Submitted until confirmed.
	record.ExchangeOrderId = exId
	record.RawResponse = rawResp
	if err := e.repo.Update(ctx, record); err != nil {
		return record, fmt.Errorf("order placed but db update failed: %w", err)
	}

	// 5. Confirm Phase (FetchOrder)
	e.ConfirmOrder(ctx, record, adapter)

	return record, nil
}

func (e *ExecutionEngine) failLocal(ctx context.Context, rec *OrderRecord, status, reason string) {
	rec.Status = status
	rec.LastError = reason
	_ = e.repo.Update(ctx, rec)
}

// ConfirmOrder polls for final status (Max 3 retries).
// This runs inline for PlaceOrder to return definitive status if possible.
func (e *ExecutionEngine) ConfirmOrder(ctx context.Context, rec *OrderRecord, adapter ExchangeAdapter) {
	// Rule: Max 3 attempts, 200~500ms interval
	maxRetries := 3

	for i := 0; i < maxRetries; i++ {
		// Small delay (backoff)
		if i > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(300 * time.Millisecond):
			}
		}

		ctxFetch, cancel := context.WithTimeout(ctx, 5*time.Second)
		status, raw, err := adapter.FetchOrder(ctxFetch, rec.Symbol, rec.ExchangeOrderId, rec.ClientId)
		cancel()

		if err != nil {
			// Persist LastError even on retry failure
			rec.LastError = err.Error()
			_ = e.repo.Update(ctx, rec)
			continue
		}

		if status != OrderStatusUnknown && status != "" {
			// Definitive status found
			rec.Status = status
			rec.RawResponse = raw // Update with latest representation
			_ = e.repo.Update(ctx, rec)
			return
		}
	}

	// If we exhausted retries and still don't know status (or got Unknown), set to Unknown
	// We only downgrade to Unknown if we are still in Submitted.
	// If we happen to be Open or something else, keep it.
	if rec.Status == OrderStatusSubmitted {
		rec.Status = OrderStatusUnknown
		rec.LastError = "fetch_confirmation_failed_retries_exhausted"
		_ = e.repo.Update(ctx, rec)
	}
}

// PlaceOrders concurrently places multiple orders.
// Returns a slice of results aligned perfectly with inputs.
func (e *ExecutionEngine) PlaceOrders(ctx context.Context, intents []OrderIntent, concurrency int) []PlaceOrderResult {
	results := make([]PlaceOrderResult, len(intents))

	// Input validation
	if len(intents) == 0 {
		return results
	}
	if concurrency <= 0 {
		concurrency = 4 // Default safe concurrency
	}

	// Semaphore
	sem := make(chan struct{}, concurrency)
	var wg sync.WaitGroup

	// We use index to ensure alignment
	for i, intent := range intents {
		// Pre-fill valid ClientId for alignment logic if missing
		// Note: Normalize will do this too, but we do it here early
		// to assume results[i].ClientId is always set.
		req := intent
		if req.ClientId == "" {
			req.ClientId = uuid.New().String()
		}

		// Initialize Result placeholder
		results[i] = PlaceOrderResult{
			ClientId: req.ClientId,
		}

		wg.Add(1)
		go func(idx int, r OrderIntent) {
			defer wg.Done()
			sem <- struct{}{}        // Acquire
			defer func() { <-sem }() // Release

			rec, err := e.PlaceOrder(ctx, r)

			// Update Result (thread-safe by index)
			results[idx].Record = rec
			results[idx].Err = err
			results[idx].ClientId = r.ClientId
		}(i, req)
	}

	wg.Wait()
	return results
}

// GetLocalOrder retrieves an order from the database without syncing.
func (e *ExecutionEngine) GetLocalOrder(ctx context.Context, clientId string) (*OrderRecord, error) {
	record, err := e.repo.GetByClientId(ctx, clientId)
	if err != nil {
		return nil, fmt.Errorf("failed to get order: %w", err)
	}
	if record == nil {
		return nil, fmt.Errorf("order not found: %s", clientId)
	}
	return record, nil
}

// FetchOrder syncs the order status from the exchange.
func (e *ExecutionEngine) FetchOrder(ctx context.Context, clientId string) (*OrderRecord, error) {
	// 1. Get Local Context
	record, err := e.GetLocalOrder(ctx, clientId)
	if err != nil {
		return nil, err
	}

	// 2. Pre-checks
	if record.ExchangeOrderId == "" {
		// If we haven't submitted yet, or failed before ID, we can't fetch.
		return record, nil
	}

	adapter, ok := e.adapters[record.Venue]
	if !ok {
		return record, fmt.Errorf("unknown venue: %s", record.Venue)
	}

	// 3. Call Adapter
	ctxFetch, cancel := context.WithTimeout(ctx, 10*time.Second) // Generous timeout for user-initiated read
	defer cancel()

	status, raw, err := adapter.FetchOrder(ctxFetch, record.Symbol, record.ExchangeOrderId, record.ClientId)
	if err != nil {
		record.LastError = err.Error()
		_ = e.repo.Update(ctx, record)
		return record, err
	}

	// 4. Update
	if status != "" && status != OrderStatusUnknown {
		record.Status = status
	}
	// Always update raw response to show "Fresh" state
	record.RawResponse = raw

	if err := e.repo.Update(ctx, record); err != nil {
		return record, fmt.Errorf("db update failed: %w", err)
	}

	return record, nil
}

// GetOrder retrieves the latest state of an order (Syncs with Exchange).
func (e *ExecutionEngine) GetOrder(ctx context.Context, clientId string) (*OrderRecord, error) {
	return e.FetchOrder(ctx, clientId)
}

// CancelOrder attempts to cancel an existing order.
func (e *ExecutionEngine) CancelOrder(ctx context.Context, clientId string) (*OrderRecord, error) {
	// 1. Retrieve Order (Local first to avoid blocking)
	record, err := e.GetLocalOrder(ctx, clientId)
	if err != nil {
		return nil, err
	}

	// 2. Check Status (Avoid unnecessary API calls)
	switch record.Status {
	case OrderStatusCanceled, OrderStatusFilled, OrderStatusRejected, OrderStatusExpired:
		return record, fmt.Errorf("cannot cancel order in state: %s", record.Status)
	}

	// 3. Adapter Lookup
	adapter, ok := e.adapters[record.Venue]
	if !ok {
		return record, fmt.Errorf("unknown venue: %s", record.Venue)
	}

	// 4. Execution
	ctxCancel, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	rawResp, err := adapter.CancelOrder(ctxCancel, record.Symbol, record.ExchangeOrderId, record.ClientId)

	if err != nil {
		return record, err
	}

	// 5. Success Update
	record.Status = OrderStatusCanceled
	record.RawResponse = rawResp
	if err := e.repo.Update(ctx, record); err != nil {
		return record, fmt.Errorf("cancel succeeded but db update failed: %w", err)
	}

	return record, nil
}
