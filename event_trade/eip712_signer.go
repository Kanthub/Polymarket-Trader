package event_trade

import (
	"fmt"
	"math/big"

	"github.com/ethereum/go-ethereum/common/math"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/signer/core/apitypes"
)

// Standard Polymarket Domain Fields (Mainnet)
const (
	PolymarketChainID          = 137
	PolymarketExchangeContract = "0xC5d563A36AE78145C45a50134d48A1215220f80a" // NegRisk Exchange
	PolymarketDomainName       = "Polymarket CTF Exchange"
	PolymarketDomainVersion    = "1"
)

// SignPolymarketOrder hashes and signs the order using the L1 Private Key.
func (c *EventTradingClient) SignPolymarketOrder(order *PolymarketL2Order) (string, error) {
	if c.PolymarketL1PrivateKey == "" {
		return "", fmt.Errorf("L1 Private Key required for signing order")
	}

	// Remove "0x" if present
	privKeyHex := c.PolymarketL1PrivateKey
	if len(privKeyHex) > 2 && privKeyHex[:2] == "0x" {
		privKeyHex = privKeyHex[2:]
	}

	privateKey, err := crypto.HexToECDSA(privKeyHex)
	if err != nil {
		return "", fmt.Errorf("invalid private key: %v", err)
	}

	// Construct EIP-712 Typed Data
	// Note: We use stringified numbers for fields in struct, but EIP-712 requires appropriate types.
	// apitypes.TypedData handles this if we provide the correct types.

	domain := apitypes.TypedDataDomain{
		Name:              PolymarketDomainName,
		Version:           PolymarketDomainVersion,
		ChainId:           math.NewHexOrDecimal256(PolymarketChainID),
		VerifyingContract: PolymarketExchangeContract,
	}

	types := apitypes.Types{
		"EIP712Domain": {
			{Name: "name", Type: "string"},
			{Name: "version", Type: "string"},
			{Name: "chainId", Type: "uint256"},
			{Name: "verifyingContract", Type: "address"},
		},
		"Order": {
			{Name: "salt", Type: "uint256"},
			{Name: "maker", Type: "address"},
			{Name: "signer", Type: "address"},
			{Name: "taker", Type: "address"},
			{Name: "tokenId", Type: "uint256"},
			{Name: "makerAmount", Type: "uint256"},
			{Name: "takerAmount", Type: "uint256"},
			{Name: "expiration", Type: "uint256"},
			{Name: "nonce", Type: "uint256"},
			{Name: "feeRateBps", Type: "uint256"},
			{Name: "side", Type: "uint8"}, // Solidity uint8 matches JSON int
			{Name: "signatureType", Type: "uint8"},
		},
	}

	// Map struct fields to EIP-712 map
	// Critical: Use (*math.HexOrDecimal256)(big.Int) for proper EIP-712 serialization of uint256
	// to avoid int64 overflow and ensure consistent hashing.

	message := map[string]interface{}{
		"salt":          (*math.HexOrDecimal256)(stringToBigInt(order.Salt)),
		"maker":         order.Maker,
		"signer":        order.Signer,
		"taker":         order.Taker,
		"tokenId":       (*math.HexOrDecimal256)(stringToBigInt(order.TokenID)),
		"makerAmount":   (*math.HexOrDecimal256)(stringToBigInt(order.MakerAmount)),
		"takerAmount":   (*math.HexOrDecimal256)(stringToBigInt(order.TakerAmount)),
		"expiration":    (*math.HexOrDecimal256)(stringToBigInt(order.Expiration)),
		"nonce":         (*math.HexOrDecimal256)(stringToBigInt(order.Nonce)),
		"feeRateBps":    (*math.HexOrDecimal256)(stringToBigInt(order.FeeRateBps)),
		"side":          (*math.HexOrDecimal256)(big.NewInt(int64(order.Side))),
		"signatureType": (*math.HexOrDecimal256)(big.NewInt(int64(order.SignatureType))),
	}

	typedData := apitypes.TypedData{
		Types:       types,
		PrimaryType: "Order",
		Domain:      domain,
		Message:     message,
	}

	// Double check hashing logic
	domainSeparator, err := typedData.HashStruct("EIP712Domain", typedData.Domain.Map())
	if err != nil {
		return "", fmt.Errorf("domain hash error: %v", err)
	}

	typedDataHash, err := typedData.HashStruct(typedData.PrimaryType, typedData.Message)
	if err != nil {
		return "", fmt.Errorf("order hash error: %v", err)
	}

	rawData := []byte(fmt.Sprintf("\x19\x01%s%s", string(domainSeparator), string(typedDataHash)))
	sighash := crypto.Keccak256(rawData)

	sig, err := crypto.Sign(sighash, privateKey)
	if err != nil {
		return "", fmt.Errorf("sign error: %v", err)
	}

	if sig[64] < 27 {
		sig[64] += 27
	}

	return fmt.Sprintf("0x%x", sig), nil
}

// Helpers
func stringToInt64(s string) int64 {
	n, _ := new(big.Int).SetString(s, 10)
	if n == nil {
		return 0
	}
	return n.Int64()
}

func stringToBigInt(s string) *big.Int {
	n, _ := new(big.Int).SetString(s, 10)
	if n == nil {
		return big.NewInt(0)
	}
	return n
}
