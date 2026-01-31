package place_order

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"
)

// OrderRepository defines the interface for order persistence.
type OrderRepository interface {
	SaveOrGet(ctx context.Context, intent OrderIntent) (record *OrderRecord, existed bool, err error)
	Update(ctx context.Context, order *OrderRecord) error
	GetByClientId(ctx context.Context, clientId string) (*OrderRecord, error)
	GetUnconfirmed(ctx context.Context) ([]*OrderRecord, error)
}

type PostgresRepo struct {
	DB *sql.DB
}

func NewPostgresRepo(db *sql.DB) *PostgresRepo {
	return &PostgresRepo{DB: db}
}

// Ensure PostgresRepo implements OrderRepository
// InitSchema creates the necessary table for orders.
func (r *PostgresRepo) InitSchema(ctx context.Context) error {
	_, err := r.DB.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS orders (
			client_id TEXT PRIMARY KEY,
			exchange_order_id TEXT,
			venue TEXT NOT NULL,
			symbol TEXT NOT NULL,
			side TEXT NOT NULL,
			type TEXT NOT NULL,
			amount DOUBLE PRECISION NOT NULL,
			price DOUBLE PRECISION NOT NULL,
			status TEXT NOT NULL,
			last_error TEXT,
			raw_request TEXT,
			raw_response TEXT,
			created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
		);
	`)
	return err
}

func (r *PostgresRepo) SaveOrGet(ctx context.Context, intent OrderIntent) (*OrderRecord, bool, error) {
	tx, err := r.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()

	now := time.Now()

	// Serialize Intent
	rawReqBytes, _ := json.Marshal(intent)
	rawReq := string(rawReqBytes)

	// Step 1: Try INSERT ... ON CONFLICT DO NOTHING
	// We explicitly insert raw_request now.
	res, err := tx.ExecContext(ctx, `
		INSERT INTO orders (client_id, venue, symbol, side, type, amount, price, status, raw_request, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
		ON CONFLICT (client_id) DO NOTHING
	`, intent.ClientId, intent.Venue, intent.Symbol, intent.Side, intent.Type, intent.Amount, intent.Price, OrderStatusNew, rawReq, now, now)

	if err != nil {
		return nil, false, fmt.Errorf("failed to insert order: %w", err)
	}

	rowsAffected, err := res.RowsAffected()
	if err != nil {
		return nil, false, fmt.Errorf("failed to check rows affected: %w", err)
	}

	// If rowsAffected == 0, it means it already existed
	existed := (rowsAffected == 0)

	// Step 2: Always SELECT the record
	row := tx.QueryRowContext(ctx, `
		SELECT client_id, exchange_order_id, venue, symbol, side, type, amount, price, status, last_error, raw_request, raw_response, created_at, updated_at
		FROM orders WHERE client_id = $1
	`, intent.ClientId)

	rec := &OrderRecord{}
	var exOrderId, lastErr, scanRawReq, rawResp sql.NullString

	err = row.Scan(
		&rec.ClientId, &exOrderId, &rec.Venue, &rec.Symbol, &rec.Side, &rec.Type, &rec.Amount, &rec.Price, &rec.Status,
		&lastErr, &scanRawReq, &rawResp, &rec.CreatedAt, &rec.UpdatedAt,
	)
	if err != nil {
		return nil, existed, fmt.Errorf("failed to scan record: %w", err)
	}

	rec.ExchangeOrderId = exOrderId.String
	rec.LastError = lastErr.String
	rec.RawRequest = scanRawReq.String
	rec.RawResponse = rawResp.String

	if err := tx.Commit(); err != nil {
		return nil, existed, err
	}

	return rec, existed, nil
}

func (r *PostgresRepo) Update(ctx context.Context, order *OrderRecord) error {
	order.UpdatedAt = time.Now()
	_, err := r.DB.ExecContext(ctx, `
		UPDATE orders 
		SET exchange_order_id = $2, status = $3, last_error = $4, raw_response = $5, updated_at = $6
		WHERE client_id = $1
	`, order.ClientId, newNullString(order.ExchangeOrderId), order.Status, newNullString(order.LastError), newNullString(order.RawResponse), order.UpdatedAt)
	return err
}

func (r *PostgresRepo) GetByClientId(ctx context.Context, clientId string) (*OrderRecord, error) {
	row := r.DB.QueryRowContext(ctx, `
		SELECT client_id, exchange_order_id, venue, symbol, side, type, amount, price, status, last_error, raw_request, raw_response, created_at, updated_at
		FROM orders WHERE client_id = $1
	`, clientId)

	rec := &OrderRecord{}
	var exOrderId, lastErr, rawReq, rawResp sql.NullString

	err := row.Scan(
		&rec.ClientId, &exOrderId, &rec.Venue, &rec.Symbol, &rec.Side, &rec.Type, &rec.Amount, &rec.Price, &rec.Status,
		&lastErr, &rawReq, &rawResp, &rec.CreatedAt, &rec.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}

	rec.ExchangeOrderId = exOrderId.String
	rec.LastError = lastErr.String
	rec.RawRequest = rawReq.String
	rec.RawResponse = rawResp.String

	return rec, nil
}

func (r *PostgresRepo) GetUnconfirmed(ctx context.Context) ([]*OrderRecord, error) {
	rows, err := r.DB.QueryContext(ctx, `
		SELECT client_id, exchange_order_id, venue, symbol, side, type, amount, price, status, last_error, raw_request, raw_response, created_at, updated_at
		FROM orders 
		WHERE status IN ($1, $2, $3)
	`, OrderStatusNew, OrderStatusSubmitted, OrderStatusUnknown)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var results []*OrderRecord
	for rows.Next() {
		rec := &OrderRecord{}
		var exOrderId, lastErr, rawReq, rawResp sql.NullString

		err := rows.Scan(
			&rec.ClientId, &exOrderId, &rec.Venue, &rec.Symbol, &rec.Side, &rec.Type, &rec.Amount, &rec.Price, &rec.Status,
			&lastErr, &rawReq, &rawResp, &rec.CreatedAt, &rec.UpdatedAt,
		)
		if err != nil {
			return nil, err
		}
		rec.ExchangeOrderId = exOrderId.String
		rec.LastError = lastErr.String
		rec.RawRequest = rawReq.String
		rec.RawResponse = rawResp.String
		results = append(results, rec)
	}
	return results, nil
}

// Helper for sql.NullString
func newNullString(s string) sql.NullString {
	if s == "" {
		return sql.NullString{Valid: false}
	}
	return sql.NullString{String: s, Valid: true}
}
