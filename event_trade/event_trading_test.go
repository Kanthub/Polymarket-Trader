package event_trade

import (
	"os"
	"testing"
)

// To run this test:
// go test -v ./event_trade/event_trading_test.go

func TestEventTrading_PlaceOrder(t *testing.T) {
	client := NewClient()

	// 1. Test Polymarket Place Order
	t.Run("Polymarket Place Order", func(t *testing.T) {
		// User Provided Credentials
		client.PolymarketAPIKey = "781950f4-a04a-9e11-69cb-94cb773a2cae"
		client.PolymarketSecret = "KkBDC7ysfnd-aE_osIOaeuiFiCrS4POBwQy2vl-nFuw="
		client.PolymarketPassphrase = "ad724cb4426ce424ff8ad4ce376eac038129ecbbd06ca1cf4b734b1f113b7df8"

		// PROXY Address (Maker)
		client.PolymarketProxyAddress = "0x4476Fe76b74d431B59BFf60c6337e4B0F4B177f6"

		// L1 Private Key (Signer) - REQUIRED
		// User: Please fill this in!
		envKey := os.Getenv("POLYMARKET_PRIVATE_KEY")
		if envKey == "" {
			t.Skip("POLYMARKET_PRIVATE_KEY is not set, skipping Signed Order test")
		}
		client.PolymarketL1PrivateKey = envKey

		// Example Order - Real Market Data
		order := PolymarketOrder{
			TokenID: "13244681086321087932946246027856416106585284024824496763706748621681543444582",
			Side:    "BUY",
			Price:   0.10, // Low price for testing
			Size:    10,
			// OrderType: "LIMIT",
			OrderType: "MARKET",
		}

		// TEST: Place Signed Order
		result, err := client.PlacePolymarketOrder(order)
		if err != nil {
			t.Logf("Polymarket Request Error: %v", err)
		} else {
			t.Logf("Polymarket Response: %s", result.RawResponse)

			if !result.IsSuccess {
				t.Logf("Order Failed: %v", result.Error)
			} else {
				t.Logf("Order SUCCESS! ID: %s", result.RawResponse)
			}
		}
	})

	// 2. Test Kalshi Place Order
	t.Run("Kalshi Place Order", func(t *testing.T) {
		key := os.Getenv("KALSHI_KEY")
		if key == "" {
			t.Skip("Skipping Kalshi test: KALSHI_KEY not set")
		}
		client.KalshiAPIKey = key

		order := KalshiOrder{
			Ticker: "KX-TEST",
			Side:   "yes",
			Action: "buy",
			Count:  1,
			Type:   "limit",
			Price:  50, // cents?
		}

		res, err := client.PlaceKalshiOrder(order)
		if err != nil {
			t.Logf("Kalshi Order Failed: %v", err)
		} else {
			t.Logf("Kalshi Response: %s", res.RawResponse)
		}
	})

	// 3. Test Opinion Place Order
	t.Run("Opinion Place Order", func(t *testing.T) {
		key := os.Getenv("OPINION_KEY")
		if key == "" {
			t.Skip("Skipping Opinion test: OPINION_KEY not set")
		}
		client.OpinionAPIKey = key

		order := OpinionOrder{
			MarketID:  "1001",
			TokenID:   "YES",
			Side:      "BUY",
			OrderType: "LIMIT",
			Price:     0.45,
			Amount:    100,
		}

		res, err := client.PlaceOpinionOrder(order)
		if err != nil {
			t.Logf("Opinion Order Failed: %v", err)
		} else {
			t.Logf("Opinion Response: %s", res.RawResponse)
		}
	})
}
