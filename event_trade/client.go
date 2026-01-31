package event_trade

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"time"
)

type EventTradingClient struct {
	HttpClient *http.Client

	// Configs
	PolymarketAPIKey       string
	PolymarketSecret       string
	PolymarketPassphrase   string
	PolymarketProxyAddress string // L2/Proxy Address, often required in headers (POLY_ADDRESS)
	PolymarketL1PrivateKey string // REQUIRED for Order Signing (EIP-712)

	KalshiAPIKey   string
	OpinionAPIKey  string
	OpinionPrivKey string // hex encoded
}

func NewClient() *EventTradingClient {
	return &EventTradingClient{
		HttpClient: &http.Client{
			Timeout: 10 * time.Second,
		},
	}
}

// --- Polymarket ---

const PolymarketBaseURL = "https://clob.polymarket.com"

// PlacePolymarketOrder now builds a SIGNED order
// PlacePolymarketOrder now uses the Python Bridge for guaranteed success
func (c *EventTradingClient) PlacePolymarketOrder(order PolymarketOrder) (*TradeResult, error) {
	// construct args
	args := map[string]interface{}{
		"token_id": order.TokenID,
		"price":    order.Price,
		"size":     order.Size,
		"side":     order.Side,
	}
	argsBytes, _ := json.Marshal(args)

	// Prepare Command
	cmd := exec.Command("python3", "polymarket_ops.py", "place_order", string(argsBytes))

	// Pass Env Vars
	cmd.Env = os.Environ()
	cmd.Env = append(cmd.Env,
		fmt.Sprintf("POLYMARKET_API_KEY=%s", c.PolymarketAPIKey),
		fmt.Sprintf("POLYMARKET_SECRET=%s", c.PolymarketSecret),
		fmt.Sprintf("POLYMARKET_PASSPHRASE=%s", c.PolymarketPassphrase),
		fmt.Sprintf("POLYMARKET_PRIVATE_KEY=%s", c.PolymarketL1PrivateKey),
	)

	output, err := cmd.CombinedOutput()
	if err != nil {
		return &TradeResult{
			IsSuccess:   false,
			Error:       fmt.Errorf("python script error: %v, output: %s", err, string(output)),
			RawResponse: string(output),
		}, nil
	}

	// Parse Output
	// Output should be the JSON response
	return &TradeResult{
		IsSuccess:   true,
		RawResponse: string(output),
	}, nil
}

func (c *EventTradingClient) BatchPlacePolymarketOrders(orders []PolymarketOrder) (*TradeResult, error) {
	url := fmt.Sprintf("%s/orders", PolymarketBaseURL)
	path := "/orders"
	return c.sendRequest("POST", url, orders, func(req *http.Request, body []byte) {
		c.addPolymarketHeaders(req, "POST", path, string(body))
	})
}

func (c *EventTradingClient) GetPolymarketOpenOrders() (*TradeResult, error) {
	url := fmt.Sprintf("%s/data/orders", PolymarketBaseURL)
	path := "/data/orders"
	// GET request body is empty
	return c.sendRequest("GET", url, nil, func(req *http.Request, body []byte) {
		c.addPolymarketHeaders(req, "GET", path, "")
	})
}

func (c *EventTradingClient) addPolymarketHeaders(req *http.Request, method, requestPath, body string) {
	if c.PolymarketAPIKey == "" || c.PolymarketSecret == "" || c.PolymarketPassphrase == "" {
		return
	}

	// Polymarket L2 API Timestamp.
	// User Requirement: Use clean Seconds (Unix Timestamp). No custom skew per instruction.
	tsVal := time.Now().Unix()
	timestamp := fmt.Sprintf("%d", tsVal)

	c.signRequest(req, timestamp, method, requestPath, body)
}

func (c *EventTradingClient) signRequest(req *http.Request, timestamp, method, requestPath, body string) {
	message := timestamp + method + requestPath + body
	// Debug print to see what we are signing
	fmt.Printf("[DEBUG] Signing Message: %s\n", message)

	// Decode the base64 secret
	// Source: py_clob_client/signing/hmac.py uses base64.urlsafe_b64decode
	// Our secret has padding '=', so URLEncoding is correct.
	secretBytes, err := base64.URLEncoding.DecodeString(c.PolymarketSecret)
	if err != nil {
		fmt.Printf("[DEBUG] Secret Decoding Failed (URLEncoding): %v\n", err)
		secretBytes = []byte(c.PolymarketSecret)
	}

	h := hmac.New(sha256.New, secretBytes)
	h.Write([]byte(message))

	// CRITICAL CHANGE: Use URLEncoding for the signature output!
	// Source: py_clob_client/signing/hmac.py -> base64.urlsafe_b64encode(h.digest())
	// Previous StdEncoding produced '+' and '/' which might be rejected or mistranslated.
	signature := base64.URLEncoding.EncodeToString(h.Sum(nil))

	// Headers: Revert to Dash-Case (POLY-API-KEY).
	// Underscores are often dropped by Nginx/Gateways.
	// Dash-case is safer and worked in previous "400 Bad Request" success.
	req.Header.Set("POLY-API-KEY", c.PolymarketAPIKey)
	req.Header.Set("POLY-SIGNATURE", signature)
	req.Header.Set("POLY-TIMESTAMP", timestamp)
	req.Header.Set("POLY-PASSPHRASE", c.PolymarketPassphrase)

	if c.PolymarketProxyAddress != "" {
		req.Header.Set("POLY-ADDRESS", c.PolymarketProxyAddress)
	}
}

// --- Kalshi ---

const KalshiBaseURL = "https://traing-api.kalshi.com/trade-api/v2"

func (c *EventTradingClient) PlaceKalshiOrder(order KalshiOrder) (*TradeResult, error) {
	url := fmt.Sprintf("%s/portfolio/orders", KalshiBaseURL)
	return c.sendRequest("POST", url, order, func(req *http.Request, body []byte) {
		// TODO: Add Authorization Bearer or API Key headers
	})
}

// --- Opinion ---

const OpinionBaseURL = "https://opinion.trade/api"

func (c *EventTradingClient) PlaceOpinionOrder(order OpinionOrder) (*TradeResult, error) {
	url := fmt.Sprintf("%s/trade", OpinionBaseURL)
	return c.sendRequest("POST", url, order, func(req *http.Request, body []byte) {
		// TODO: Sign payload with Private Key and add headers
	})
}

// --- Helper ---

func (c *EventTradingClient) sendRequest(method, url string, payload interface{}, authFn func(*http.Request, []byte)) (*TradeResult, error) {
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal error: %w", err)
	}

	req, err := http.NewRequest(method, url, bytes.NewBuffer(data))
	if err != nil {
		return nil, fmt.Errorf("create request error: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "EventTradingBot/1.0")
	req.Header.Set("Accept", "application/json")

	if authFn != nil {
		authFn(req, data)
	}

	resp, err := c.HttpClient.Do(req)
	if err != nil {
		return &TradeResult{IsSuccess: false, Error: err}, err
	}
	defer resp.Body.Close()

	bodyBytes, _ := io.ReadAll(resp.Body)

	result := &TradeResult{
		RawResponse: string(bodyBytes),
	}

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		result.IsSuccess = true
	} else {
		result.IsSuccess = false
		result.Error = fmt.Errorf("api returned status %d: %s", resp.StatusCode, string(bodyBytes))
	}

	return result, nil
}
