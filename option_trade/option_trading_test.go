package place_order

import (
	"context"
	"fmt"
	"log"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	ccxt "github.com/ccxt/ccxt/go/v4"
)

// ==========================================
// 1. 全局配置与安全开关
// ==========================================

// Global Safety Switch
// 设为 true: 仅打印参数，不发送 Create/Cancel 请求，不查单
// 设为 false: 发送真实请求 (建议配合 Testnet)
const DryRun = false

// Test Configuration
var (
	// 如果不设置环境变量，会自动跳过对应交易所
	// 格式: EXCHANGE_APIKEY, EXCHANGE_SECRET, EXCHANGE_PASSWORD
	EnvPrefixes = []string{"DERIBIT", "OKX", "BYBIT", "BINANCE"}

	// 测试用的 Base Currency
	TestBase = "BTC"
)

type TestResult struct {
	Exchange    string
	LoadMarkets string
	CreateLimit string
	FetchOrder  string
	CancelOrder string
	BatchOrder  string
	Note        string
}

var results []TestResult

// ==========================================
// 2. 辅助工具函数
// ==========================================

func getEnv(exchName, suffix string) string {
	key := strings.ToUpper(exchName) + "_" + suffix
	// 优先找 TEST_ 前缀 (e.g. OKX_TEST_APIKEY)
	if val := os.Getenv(strings.ToUpper(exchName) + "_TEST_" + suffix); val != "" {
		return val
	}
	return os.Getenv(key)
}

// 动态寻找一个合适的期权合约 (OTM Call)
// 策略: 找 7-60 天到期, 行权价 > 指数价格 * 1.1 (深度虚值), 避免误成交
// 使用 ccxt.IExchange 接口以支持所有 Typed 交易所
func findSafeOptionSymbol_1(ctx context.Context, exch ccxt.IExchange, base string) (string, float64, float64, error) {
	// 1. 获取当前指数价格 (用于计算 OTM)
	tickerSymbol := base + "/USDT"
	if exch.GetId() == "deribit" {
		tickerSymbol = base + "-PERPETUAL"
	} else if exch.GetId() == "okx" {
		tickerSymbol = base + "-USDT-SWAP"
	}

	currentPrice := 100000.0 // Fallback
	// exch is IExchange (Typed), FetchTicker returns (Ticker, error)
	ticker, err := exch.FetchTicker(tickerSymbol)
	if err == nil && ticker.Last != nil && *ticker.Last > 0 {
		currentPrice = *ticker.Last
	}

	markets, err := exch.LoadMarkets()
	if err != nil {
		return "", 0, 0, err
	}

	var candidates []ccxt.MarketInterface
	now := time.Now().UnixMilli()
	msPerDay := int64(24 * 60 * 60 * 1000)

	getString := func(s *string) string {
		if s == nil {
			return "nil"
		}
		return *s
	}
	getFloat := func(f *float64) float64 {
		if f == nil {
			return 0
		}
		return *f
	}

	// Helper to find candidates with specific criteria
	findCandidates := func(minDays, maxDays int64, strikeRatio float64) []ccxt.MarketInterface {
		var cands []ccxt.MarketInterface

		// Debug counters
		passedType, passedBase, passedActive, passedExpiry, passedOptionType, passedStrike := 0, 0, 0, 0, 0, 0
		checkCount := 0

		for _, m := range markets {
			// Debug: print first few options BEFORE any filtering
			if checkCount < 5 {
				log.Printf("[%s] CHECK MKT Raw: Symbol=%v, Type=%v, Base=%v, Active=%v",
					exch.GetId(),
					getString(m.Symbol),
					getString(m.Type),
					getString(m.BaseCurrency),
					m.Active)
				checkCount++
			}

			if m.Type == nil || *m.Type != "option" {
				continue
			}
			passedType++

			if m.BaseCurrency == nil || *m.BaseCurrency != base {
				continue
			}
			passedBase++

			if m.Active != nil && !*m.Active {
				continue
			}
			passedActive++

			// Expiry check
			expiry := int64(0)
			if m.Expiry != nil {
				expiry = *m.Expiry
			}
			daysToExpiry := (expiry - now) / msPerDay

			// Debug: print first few options to see what they look like
			if checkCount < 5 {
				log.Printf("[%s] CHECK MKT: Symbol=%v, ExpiryDays=%d, Type=%v, Strike=%v",
					exch.GetId(),
					getString(m.Symbol),
					daysToExpiry,
					getString(m.OptionType),
					getFloat(m.Strike))
				checkCount++
			}

			if daysToExpiry < minDays || daysToExpiry > maxDays {
				continue
			}
			passedExpiry++

			// Type check (Case insensitive)
			if m.OptionType == nil || strings.ToLower(*m.OptionType) != "call" {
				continue
			}
			passedOptionType++

			// Strike check (OTM)
			if m.Strike == nil || *m.Strike < currentPrice*strikeRatio {
				continue
			}
			passedStrike++

			cands = append(cands, m)
		}

		if len(cands) == 0 {
			log.Printf("[%s] Filter Stats: Type=%d, Base=%d, Active=%d, Expiry(%d-%d)=%d, Call=%d, Strike(>%.0f)=%d",
				exch.GetId(), passedType, passedBase, passedActive, minDays, maxDays, passedExpiry, passedOptionType, currentPrice*strikeRatio, passedStrike)
		}
		return cands
	}

	// Strategy 1: Strict (Ideal for testing) - 3 to 60 days, 5% OTM
	candidates = findCandidates(3, 60, 1.05)

	// Strategy 2: Relaxed (Fallback) - 0 to 90 days, Just OTM
	if len(candidates) == 0 {
		log.Printf("[%s] Strict option search failed, trying relaxed criteria...", exch.GetId())
		candidates = findCandidates(0, 90, 1.01) // Allow 0 days (expiring today)
	}

	if len(candidates) == 0 {
		return "", 0, 0, fmt.Errorf("no safe OTM option found for %s (Price ref: %.0f) after relaxed search", base, currentPrice)
	}

	// Select the first one (usually closest expiry/strike due to map iteration order?? No, map order is random)
	// Ideally we should sort, but for test connectivity random OTM is fine.
	selected := candidates[0]

	// Determine Amount using Limits
	amount := 1.0
	if selected.Limits.Amount.Min != nil && *selected.Limits.Amount.Min > 0 {
		amount = *selected.Limits.Amount.Min
	}
	// Clamp amount if needed (e.g. Binance min might be 0.01)
	if amount < 0.01 {
		amount = 0.01
	}

	symbol := ""
	if selected.Symbol != nil {
		symbol = *selected.Symbol
	}

	expiryDate := ""
	if selected.ExpiryDatetime != nil {
		expiryDate = *selected.ExpiryDatetime
	}

	strike := 0.0
	if selected.Strike != nil {
		strike = *selected.Strike
	}

	// Fetch actual market price for the option
	optTicker, err := exch.FetchTicker(symbol)
	if err != nil {
		return "", 0, 0, fmt.Errorf("failed to fetch option ticker for %s: %v", symbol, err)
	}

	optionPrice := 0.0
	// Strategy: Use exact market price to avoid Tick Size errors.
	if optTicker.Bid != nil && *optTicker.Bid > 0 {
		optionPrice = *optTicker.Bid
	} else if optTicker.Ask != nil && *optTicker.Ask > 0 {
		optionPrice = *optTicker.Ask
	} else if optTicker.Last != nil && *optTicker.Last > 0 {
		optionPrice = *optTicker.Last
	}

	limitPrice := optionPrice

	if limitPrice == 0 {
		// Fallback for Testnet where liquidity might be zero
		log.Printf("[%s] No market price for %s, using fallback.", exch.GetId(), symbol)
		if strings.Contains(symbol, "USDC") || strings.Contains(symbol, "USDT") {
			limitPrice = 20.0
		} else {
			limitPrice = 0.0005
		}
	}

	// Clamp limitPrice to prevent "less than min tick" error
	if strings.Contains(symbol, "USDC") || strings.Contains(symbol, "USDT") {
		if limitPrice < 5.0 {
			limitPrice = 5.0
		}
	} else {
		if limitPrice < 0.0001 {
			limitPrice = 0.0001
		}
	}

	log.Printf("[%s] Selected OTM Option: %s (Strike: %.0f, RefUnderlying: %.0f, RefMarketPrice: %.4f, LimitPrice: %.4f, Expiry:Str %s)",
		exch.GetId(), symbol, strike, currentPrice, optionPrice, limitPrice, expiryDate)

	return symbol, amount, limitPrice, nil
}

// ==========================================
// 3. 测试主入口
// ==========================================

func TestOptionTrading(t *testing.T) {
	// 定义要测试的交易所
	exchanges := []struct {
		Id      string
		Options map[string]interface{}
	}{
		{"deribit", nil},
		{"okx", nil},
		{"bybit", map[string]interface{}{
			"recvWindow":              60000, // Maximize recvWindow (60s) for Testnet lag
			"adjustForTimeDifference": true,  // Try to enable auto-sync if supported
		}},
		{"binance", nil},
	}

	for _, cfg := range exchanges {
		t.Run(cfg.Id, func(t *testing.T) {
			res := TestResult{Exchange: cfg.Id, LoadMarkets: "Skip", CreateLimit: "Skip", FetchOrder: "Skip", CancelOrder: "Skip", BatchOrder: "Skip"}

			// 1. 初始化
			apiKey := getEnv(cfg.Id, "APIKEY")
			secret := getEnv(cfg.Id, "SECRET")
			password := getEnv(cfg.Id, "PASSWORD")

			if apiKey == "" {
				res.Note = "No API Key found, skipped"
				results = append(results, res)
				t.Skip("No API Key configured for " + cfg.Id)
				return
			}

			// Base options for all exchanges
			// Base options for all exchanges
			exchangeOptions := map[string]interface{}{"defaultType": "option"}
			// Global options injection (Critical for Batch Orders where per-order params aren't supported in Go)
			if cfg.Id == "okx" {
				exchangeOptions["tdMode"] = "isolated"
			}

			// Merge exchange-specific options
			if cfg.Options != nil {
				for k, v := range cfg.Options {
					exchangeOptions[k] = v
				}
			}

			// Construct the main exchange config map
			exchangeConfig := map[string]interface{}{
				"apiKey":      apiKey,
				"secret":      secret,
				"options":     exchangeOptions, // Pass the merged options here
				"defaultType": "option",        // Ensure root-level defaultType for URL switching
			}
			if password != "" {
				exchangeConfig["password"] = password
			}

			// Use CreateExchange to get IExchange interface (Typed)
			exch := ccxt.CreateExchange(cfg.Id, exchangeConfig)
			if exch == nil {
				res.Note = "Init failed: CreateExchange returned nil"
				results = append(results, res)
				t.Fatalf("Init failed for %s", cfg.Id)
			}

			exch.SetSandboxMode(true) // 强制 Testnet

			// 2. Load Markets
			t.Logf("[%s] Loading Markets...", cfg.Id)
			ctx := context.Background()
			symbol, amount, limitPrice, err := findSafeOptionSymbol_1(ctx, exch, TestBase)
			if err != nil {
				res.LoadMarkets = "Fail"
				res.Note = "Find Symbol fail: " + err.Error()
				results = append(results, res)
				if cfg.Id == "binance" {
					t.Logf("Binance load markets failed (likely Testnet limitation): %v", err)
					t.Skip("Binance Options Testnet unavailable/unsupported, skipping")
				}
				t.Fatalf("Failed to find symbol: %v", err)
			}
			res.LoadMarkets = "OK"

			// 3. 准备下单参数
			// Use the calculated limit price from findSafeOptionSymbol_1
			price := limitPrice

			// 额外参数
			params := map[string]interface{}{}
			if cfg.Id == "okx" {
				// Try "isolated" mode to bypass Cross Margin "No Net Long" restriction
				// and "cash" mode error.
				params["tdMode"] = "isolated"
			}

			// 4. Create Order (Limit Buy)
			var orderId string
			t.Logf("[%s] Testing CreateOrder (Limit Buy) on %s @ %v...", cfg.Id, symbol, price)

			if DryRun {
				t.Logf("[DryRun] Skipping API Call. Params: symbol=%s, type=limit, side=buy, amt=%v, price=%v, params=%v", symbol, amount, price, params)
				res.CreateLimit = "DryRun"
				res.FetchOrder = "DryRun"
				res.CancelOrder = "DryRun"
				res.BatchOrder = "DryRun"
				res.Note = "DryRun passed"
				results = append(results, res)
				return // DryRun 结束
			}

			// Real Run
			// CreateOrder(symbol, type, side, amount, options...)
			// Price passed via WithCreateOrderPrice
			order, err := exch.CreateOrder(symbol, "limit", "buy", amount,
				ccxt.WithCreateOrderPrice(price),
				ccxt.WithCreateOrderParams(params))

			if err != nil {
				res.CreateLimit = "Fail: " + err.Error()
				results = append(results, res)
				t.Fatalf("CreateOrder failed: %v", err)
			}
			res.CreateLimit = "OK"
			if order.Id != nil {
				orderId = *order.Id
			}
			t.Logf("Order Placed! ID: %s", orderId)

			// 5. Fetch Order
			time.Sleep(1 * time.Second) // Wait for propagation
			t.Logf("[%s] Testing FetchOrder %s...", cfg.Id, orderId)
			// FetchOrder(id, options...) -> WithFetchOrderSymbol
			orderStatus := ""
			fetchParams := map[string]interface{}{}
			if cfg.Id == "bybit" {
				fetchParams["acknowledged"] = true
			}
			fetched, err := exch.FetchOrder(orderId, ccxt.WithFetchOrderSymbol(symbol), ccxt.WithFetchOrderParams(fetchParams))
			if err != nil {
				res.FetchOrder = "Fail: " + err.Error()
				t.Errorf("FetchOrder failed: %v", err)
			} else {
				if fetched.Id != nil && *fetched.Id != orderId {
					res.FetchOrder = "Fail: ID Mismatch"
					t.Errorf("Fetched ID mismatch")
				} else {
					res.FetchOrder = "OK"
					if fetched.Status != nil {
						orderStatus = *fetched.Status
					}
					t.Logf("Fetched Order Status: %s", orderStatus)
					t.Logf("Fetched Order Details: ID=%s, Filled=%v, Remaining=%v, Info=%+v", *fetched.Id, fetched.Filled, fetched.Remaining, fetched.Info)
				}
			}

			// 6. Cancel Order
			t.Logf("[%s] Testing CancelOrder %s (Status: %s)...", cfg.Id, orderId, orderStatus)
			if orderStatus == "closed" || orderStatus == "filled" || orderStatus == "canceled" {
				res.CancelOrder = "Skip (Already Closed)"
				t.Logf("Order already %s, skipping cancel", orderStatus)
			} else {
				_, err = exch.CancelOrder(orderId, ccxt.WithCancelOrderSymbol(symbol))
				if err != nil {
					res.CancelOrder = "Fail: " + err.Error()
					t.Errorf("CancelOrder failed: %v", err)
				} else {
					res.CancelOrder = "OK"
					t.Logf("Order Cancelled")
				}
			}

			// ==========================================
			// 6.5 Test CreateOrder (Market Buy)
			// ==========================================
			t.Logf("[%s] Testing CreateOrder (Market Buy) on %s...", cfg.Id, symbol)
			// Ensure we have liquidity (Ask) before market buying
			// We can reuse the ticker we might have fetched implicitly, or just try.
			// Market buying options can be risky or disabled.

			// We need to fetch ticker again or assume previous analysis holds?
			// Let's fetch ticker to be safe and ensure there is an Ask.
			mktTicker, err := exch.FetchTicker(symbol)
			if err != nil {
				t.Logf("Could not fetch ticker for Market Buy check: %v", err)
			} else if mktTicker.Ask == nil || *mktTicker.Ask <= 0 {
				t.Logf("No Ask price (liquidity) for %s, skipping Market Buy test.", symbol)
			} else {
				// Execute Market Buy
				// Note: For Deribit, avoid passing price for market orders.
				mktOrder, err := exch.CreateOrder(symbol, "market", "buy", amount, ccxt.WithCreateOrderParams(params))
				if err != nil {
					t.Logf("CreateOrder (Market) failed: %v", err)
					// Don't fail the whole test, just log it as Market orders might be disabled
					res.BatchOrder = "Market Buy Fail: " + err.Error()
				} else {
					mktId := ""
					if mktOrder.Id != nil {
						mktId = *mktOrder.Id
					}
					t.Logf("Market Order Placed! ID: %s", mktId)

					// Fetch and check status
					time.Sleep(1 * time.Second)
					fetchedMkt, err := exch.FetchOrder(mktId, ccxt.WithFetchOrderSymbol(symbol))
					if err != nil {
						t.Errorf("FetchOrder (Market) failed: %v", err)
					} else {
						status := "unknown"
						if fetchedMkt.Status != nil {
							status = *fetchedMkt.Status
						}
						t.Logf("Market Order Status: %s", status)

						// If not filled/closed, we should cancel it to clean up
						if status == "open" {
							_, err := exch.CancelOrder(mktId, ccxt.WithCancelOrderSymbol(symbol))
							if err != nil {
								t.Logf("Failed to cancel open market order: %v", err)
							} else {
								t.Logf("Open Market order cancelled.")
							}
						}
					}
				}
			}

			// 7. Batch Orders (CreateOrders)
			// Binance Options 暂不支持 CreateOrders
			if cfg.Id == "binance" {
				res.BatchOrder = "Skip (Binance N/A)"
				t.Logf("Skipping Batch Order for Binance (Not Supported)")
			} else {
				t.Logf("[%s] Testing CreateOrders (Batch)...", cfg.Id)
				// Create 2 identical limit orders using Application-Level Batch (Concurrent)
				// work-around for CCXT Go `OrderRequest` lacking `Params` field.

				type MyOrderRequest struct {
					Symbol string
					Type   string
					Side   string
					Amount float64
					Price  float64
					Params map[string]interface{}
				}

				MakeOrders := func(ex ccxt.IExchange, orders []MyOrderRequest) ([]string, error) {
					var wg sync.WaitGroup
					var ids []string
					var errs []string
					var mu sync.Mutex

					for _, ord := range orders {
						wg.Add(1)
						go func(o MyOrderRequest) {
							defer wg.Done()
							// Call CreateOrder (Single) which supports Params
							// Signature appears to be: symbol, type, side, amount, options... (price is an option)
							res, err := ex.CreateOrder(o.Symbol, o.Type, o.Side, o.Amount, ccxt.WithCreateOrderPrice(o.Price), ccxt.WithCreateOrderParams(o.Params))
							mu.Lock()
							defer mu.Unlock()
							if err != nil {
								// Extract error message safely
								if err != nil {
									errs = append(errs, err.Error())
								}
							} else {
								// Check ID directly (Order is a struct in Go CCXT usually, or verify return type)
								// If CreateOrder returns (Order, error), Order is a struct.
								if res.Id != nil {
									ids = append(ids, *res.Id)
								}
							}
						}(ord)
					}
					wg.Wait()

					if len(errs) > 0 {
						return ids, fmt.Errorf("errors: %v", strings.Join(errs, "; "))
					}
					return ids, nil
				}

				batchOrders := []MyOrderRequest{
					{
						Symbol: symbol,
						Type:   "limit",
						Side:   "buy",
						Amount: amount,
						Price:  limitPrice,
						Params: params, // Pass exchange-specific params (e.g. tdMode)
					},
					{
						Symbol: symbol,
						Type:   "limit",
						Side:   "buy",
						Amount: amount,
						Price:  limitPrice,
						Params: params,
					},
				}

				createdIds, err := MakeOrders(exch, batchOrders)
				if err != nil {
					// Check partial success
					if len(createdIds) > 0 {
						// Should cleanup partially created
						for _, id := range createdIds {
							exch.CancelOrder(id, ccxt.WithCancelOrderSymbol(symbol))
						}
					}
					res.BatchOrder = "Fail: " + err.Error()
					t.Errorf("[%s] MakeOrders (Concurrent) failed: %v", cfg.Id, err)
				} else {
					if len(createdIds) != 2 {
						res.BatchOrder = fmt.Sprintf("Fail: Wanted 2, got %d", len(createdIds))
						t.Errorf("MakeOrders count mismatch")
					} else {
						res.BatchOrder = "OK (Concurrent)"
						for _, id := range createdIds {
							t.Logf("Concurrent Order Created: %s", id)
						}

						// Cleanup: Cancel the batch orders
						t.Logf("Cleaning up batch orders...")
						for _, id := range createdIds {
							exch.CancelOrder(id, ccxt.WithCancelOrderSymbol(symbol))
						}
					}
				}
			}

			results = append(results, res)
		})
	}

	// 8. 打印总结
	t.Cleanup(func() {
		fmt.Printf("\n\n================ TEST SUMMARY ================\n")
		fmt.Printf("%-10s | %-12s | %-12s | %-12s | %-12s | %-12s | %s\n",
			"Exchange", "LoadMarkets", "CreateLimit", "FetchOrder", "CancelOrder", "BatchOrder", "Notes")
		fmt.Println(strings.Repeat("-", 100))

		for _, r := range results {
			fmt.Printf("%-10s | %-12s | %-12s | %-12s | %-12s | %-12s | %s\n",
				r.Exchange, r.LoadMarkets, r.CreateLimit, r.FetchOrder, r.CancelOrder, r.BatchOrder, r.Note)
		}
		fmt.Println(strings.Repeat("-", 100))
		if DryRun {
			fmt.Println("* DRY RUN MODE: No real orders were sent.")
		}
	})
}
