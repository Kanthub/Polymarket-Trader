package place_order

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	ccxt "github.com/ccxt/ccxt/go/v4"
)

// ==========================================
// MemoryRepo for Testing without Postgres
// ==========================================
type MemoryRepo struct {
	mu     sync.Mutex
	orders map[string]*OrderRecord
}

func NewMemoryRepo() *MemoryRepo {
	return &MemoryRepo{
		orders: make(map[string]*OrderRecord),
	}
}

func (r *MemoryRepo) SaveOrGet(ctx context.Context, intent OrderIntent) (*OrderRecord, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if rec, ok := r.orders[intent.ClientId]; ok {
		return rec, true, nil
	}

	rec := &OrderRecord{
		ClientId:   intent.ClientId,
		Venue:      intent.Venue,
		Symbol:     intent.Symbol,
		Side:       intent.Side,
		Type:       intent.Type,
		Amount:     intent.Amount,
		Price:      intent.Price,
		Status:     OrderStatusNew,
		CreatedAt:  time.Now(),
		UpdatedAt:  time.Now(),
		RawRequest: fmt.Sprintf("%+v", intent),
	}
	r.orders[intent.ClientId] = rec
	return rec, false, nil
}

func (r *MemoryRepo) Update(ctx context.Context, order *OrderRecord) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	order.UpdatedAt = time.Now()
	// In memory, pointer update is immediate, but we simulate persistence
	r.orders[order.ClientId] = order
	return nil
}

func (r *MemoryRepo) GetByClientId(ctx context.Context, clientId string) (*OrderRecord, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if rec, ok := r.orders[clientId]; ok {
		return rec, nil
	}
	return nil, nil
}

func (r *MemoryRepo) GetUnconfirmed(ctx context.Context) ([]*OrderRecord, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var list []*OrderRecord
	for _, rec := range r.orders {
		if rec.Status == OrderStatusNew || rec.Status == OrderStatusSubmitted || rec.Status == OrderStatusUnknown {
			list = append(list, rec)
		}
	}
	return list, nil
}

// ==========================================
// Helper: Symbol Search (OTM Call)
// ==========================================
func findSafeOptionSymbol(ctx context.Context, exch ccxt.IExchange, base string) (string, float64, float64, error) {
	// 1. Get Reference Price
	tickerSymbol := base + "/USDT"
	if exch.GetId() == "deribit" {
		tickerSymbol = base + "-PERPETUAL"
	} else if exch.GetId() == "okx" {
		tickerSymbol = base + "-USDT-SWAP"
	}

	currentPrice := 2500.0 // Fallback (ETH)
	ticker, err := exch.FetchTicker(tickerSymbol)
	if err == nil && ticker.Last != nil && *ticker.Last > 0 {
		currentPrice = *ticker.Last
	}

	// 2. Load Markets
	markets, err := exch.LoadMarkets()
	if err != nil {
		return "", 0, 0, err
	}

	// Candidates buckets
	var usdtCandidates []ccxt.MarketInterface
	var otherCandidates []ccxt.MarketInterface

	now := time.Now().UnixMilli()
	msPerDay := int64(24 * 60 * 60 * 1000)

	// Filter Logic
	for _, m := range markets {
		// Basic Checks
		if m.Type == nil || *m.Type != "option" {
			continue
		}
		if m.BaseCurrency == nil || *m.BaseCurrency != base {
			continue
		}

		// Expiry: 7 to 60 days
		expiry := int64(0)
		if m.Expiry != nil {
			expiry = *m.Expiry
		}
		days := (expiry - now) / msPerDay
		if days < 7 || days > 60 {
			continue
		}

		// Type: Call only
		if m.OptionType == nil || strings.ToLower(*m.OptionType) != "call" {
			continue
		}

		// Strike: > 105% Current Price (OTM)
		if m.Strike == nil || *m.Strike < currentPrice*1.05 {
			continue
		}

		// Bucketize by Currency
		symbol := ""
		if m.Symbol != nil {
			symbol = *m.Symbol
		}
		if strings.Contains(symbol, "USDT") {
			usdtCandidates = append(usdtCandidates, m)
		} else {
			otherCandidates = append(otherCandidates, m)
		}
	}

	// Prioritize USDT candidates as requested
	candidates := usdtCandidates
	if len(candidates) == 0 {
		// Fallback to others if no USDT found (e.g. Deribit)
		candidates = otherCandidates
	}

	if len(candidates) == 0 {
		return "", 0, 0, fmt.Errorf("no safe OTM option found for %s > %.0f", base, currentPrice)
	}

	// Optimization: Sort by Strike Descending (Deep OTM = Cheaper)
	sort.Slice(candidates, func(i, j int) bool {
		s1 := 0.0
		if candidates[i].Strike != nil {
			s1 = *candidates[i].Strike
		}
		s2 := 0.0
		if candidates[j].Strike != nil {
			s2 = *candidates[j].Strike
		}
		return s1 > s2 // High Strike first (Deep OTM Call)
	})

	// 3. Find Cheap Option (< $10)
	for _, m := range candidates {
		symbol := *m.Symbol

		// Fetch Ticker to check actual price
		optTicker, err := exch.FetchTicker(symbol)
		if err != nil {
			continue
		}

		price := 0.0001 // floor
		if optTicker.Ask != nil && *optTicker.Ask > 0 {
			price = *optTicker.Ask
		} else if optTicker.Last != nil && *optTicker.Last > 0 {
			price = *optTicker.Last
		}

		// Threshold definition
		threshold := 10.0 // $10 for USDT matched
		if !strings.Contains(symbol, "USDT") && !strings.Contains(symbol, "USDC") && !strings.Contains(symbol, "USD") {
			// Crypto-margined logic
			threshold = 0.005 // Approx $12 ETH
			if base == "BTC" {
				threshold = 0.0002 // Approx $20 BTC
			}
		}

		if price > 0 && price <= threshold {
			// Found it! Use this symbol.
			amount := 1.0
			if m.Limits.Amount.Min != nil && *m.Limits.Amount.Min > 0 {
				amount = *m.Limits.Amount.Min
			}
			if amount < 0.1 {
				amount = 0.1
			}

			// Return the exact Ask price to limit-buy exactly at market (or slightly better)
			return symbol, amount, price, nil
		}
	}

	return "", 0, 0, fmt.Errorf("no cheap option found (<$10) among %d candidates", len(candidates))
}

// Helper to load .env file
func loadEnv(filepath string) {
	content, err := os.ReadFile(filepath)
	if err != nil {
		return // File not found, ignore
	}
	lines := strings.Split(string(content), "\n")
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.SplitN(line, "=", 2)
		if len(parts) == 2 {
			os.Setenv(strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1]))
		}
	}
}

// ==========================================
// Integration Test w/ Real Engine & OTM Search
// ==========================================
func TestRealEngineFlow(t *testing.T) {
	// 0. Load Env from file if exists
	loadEnv(".env.test")

	// 1. Config (From Env)
	exchName := "okx" // Default to OKX for USDT test
	if os.Getenv("EXCHANGE_ID") != "" {
		exchName = os.Getenv("EXCHANGE_ID")
	}

	apiKey := os.Getenv("OKX_APIKEY")
	secret := os.Getenv("OKX_SECRET")
	password := os.Getenv("OKX_PASSWORD")

	if apiKey == "" {
		t.Skip("Skipping Real Engine Test: No OKX_APIKEY set")
	}

	// 2. Initialize CCXT Exchange
	config := map[string]interface{}{
		"apiKey":      apiKey,
		"secret":      secret,
		"password":    password,
		"defaultType": "option",
		"options": map[string]interface{}{
			"tdMode": "isolated",
		},
	}
	ex := ccxt.CreateExchange(exchName, config)
	if ex == nil {
		t.Fatalf("Failed to create exchange %s", exchName)
	}
	// Sandbox handling
	if os.Getenv("USE_MAINNET") != "true" {
		t.Log("Using Sandbox Mode (Set USE_MAINNET=true for Real Funds)")
		ex.SetSandboxMode(true)
	}

	// 3. Initialize Repo
	repo := NewMemoryRepo()

	// 4. Initialize Adapters
	adapters := make(map[string]ExchangeAdapter)
	adapters[VenueOKX] = NewOKXAdapter(ex)

	// 5. Initialize Engine
	engine := NewExecutionEngine(repo, adapters)

	// 6. Execute Flow
	ctx := context.Background()

	// A. Dynamic Symbol Search
	// Use ETH as it is liquid and cheaper than BTC usually, works with 'integrated' accounts often.
	baseCoin := "ETH"
	t.Logf("Searching for Safe OTM Option on %s (%s)...", exchName, baseCoin)
	symbol, amount, price, err := findSafeOptionSymbol(ctx, ex, baseCoin)
	if err != nil {
		t.Fatalf("Symbol Search Failed: %v", err)
	}
	t.Logf("Found Symbol: %s | Amount: %v | Price: %v", symbol, amount, price)

	intent := OrderIntent{
		Venue:  VenueOKX, // Use constant if possible, or string "okx"
		Symbol: symbol,
		Side:   "buy",
		Type:   "limit",
		Amount: amount,
		Price:  price,
	}

	// B. Call PlaceOrder
	t.Logf("Placing Order: %+v", intent)
	rec, err := engine.PlaceOrder(ctx, intent)
	if err != nil {
		t.Fatalf("Engine PlaceOrder Failed: %v", err)
	}
	t.Logf("Order Placed! ID=%s Status=%s", rec.ExchangeOrderId, rec.Status)

	// C. Call FetchOrder (GetOrder) - Wait a bit for status update
	time.Sleep(2 * time.Second)
	t.Log("Testing GetOrder (Active Sync)...")
	fetchedRec, err := engine.GetOrder(ctx, rec.ClientId)
	if err != nil {
		t.Errorf("Fetch failed: %v", err)
	} else {
		t.Logf("Fetched Updated Status: %s", fetchedRec.Status)
		t.Logf("Raw Response: %s", fetchedRec.RawResponse)
	}

	// D. Call CancelOrder (only if open)
	if fetchedRec.Status == OrderStatusOpen || fetchedRec.Status == OrderStatusNew || fetchedRec.Status == OrderStatusSubmitted {
		t.Log("Testing CancelOrder...")
		cancelRec, err := engine.CancelOrder(ctx, rec.ClientId)
		if err != nil {
			t.Errorf("Cancel failed: %v", err)
		} else {
			t.Logf("Cancel Result: Status=%s", cancelRec.Status)
		}
	} else {
		t.Logf("Order state is %s, skipping CancelOrder.", fetchedRec.Status)
	}

}
