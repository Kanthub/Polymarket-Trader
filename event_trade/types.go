package event_trade

// Polymarket Order
// 核心逻辑：Crypto-Native (CTF Standard)
// TokenID 指定“资产” (YES Token 或 NO Token)
// Side 指定“动作” (BUY 买入 / SELL 卖出)
// 举例：
// - 看多 (Bullish): Buy YES (TokenID=YES, Side=BUY)
// - 止盈/平仓 (Close Long): Sell YES (TokenID=YES, Side=SELL)
// - 看空 (Bearish): Buy NO (TokenID=NO, Side=BUY)
type PolymarketOrder struct {
	MarketID  string  `json:"marketId"`
	TokenID   string  `json:"tokenId"` // 资产ID: 指定交易哪个结果代币 (YES/NO)
	Side      string  `json:"side"`    // 动作: "BUY"(买入) 或 "SELL"(卖出)
	Price     float64 `json:"price"`   // 价格: 0~1
	Size      float64 `json:"size"`
	OrderType string  `json:"orderType"` // "LIMIT" or "MARKET"
}

// PolymarketL2Order represents the EIP-712 Order structure
type PolymarketL2Order struct {
	Salt          string `json:"salt"` // Int string
	Maker         string `json:"maker"`
	Signer        string `json:"signer"`
	Taker         string `json:"taker"`
	TokenID       string `json:"tokenId"`
	MakerAmount   string `json:"makerAmount"`
	TakerAmount   string `json:"takerAmount"`
	Expiration    string `json:"expiration"` // Int string
	Nonce         string `json:"nonce"`      // Int string
	FeeRateBps    string `json:"feeRateBps"` // Int string
	Side          int    `json:"side"`       // 0=BUY, 1=SELL
	SignatureType int    `json:"signatureType"`
}

// PolymarketOrderRequest is the payload for POST /orders
type PolymarketOrderRequest struct {
	Order     PolymarketL2Order `json:"order"`
	Signature string            `json:"signature"`
	Owner     string            `json:"owner"`
	OrderType string            `json:"orderType"`
}

// Kalshi Order
// 核心逻辑：US Regulated (Futures/Options style)
// Side 指定“结果” (yes/no)
// Action 指定“动作” (buy/sell)
// 举例：
// - 看多: Side=yes, Action=buy
// - 平仓: Side=yes, Action=sell
type KalshiOrder struct {
	Ticker string  `json:"ticker"` // Market ID
	Side   string  `json:"side"`   // 结果方向: "yes" or "no"
	Action string  `json:"action"` // 交易动作: "buy" or "sell"
	Count  int     `json:"count"`
	Type   string  `json:"type"`  // "limit" or "market"
	Price  float64 `json:"price"` // Usually in cents for Kalshi
}

// Opinion Order
type OpinionOrder struct {
	MarketID  string  `json:"marketId"`
	TokenID   string  `json:"tokenId"`
	Side      string  `json:"side"` // "BUY" or "SELL"
	OrderType string  `json:"orderType"`
	Price     float64 `json:"price"`
	Amount    float64 `json:"amount"`
}

type TradeResult struct {
	OrderId     string
	IsSuccess   bool
	Error       error
	RawResponse string
}
