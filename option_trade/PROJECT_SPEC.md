# 统一多交易所期权下单系统 (Option Execution System) 技术规格说明书 (SPEC)

## 1. 项目概述

本系统旨在构建一个高性能、高可靠、且具备高度扩展性的**统一期权下单网关**。其核心目标是屏蔽不同数字货币交易所（如 OKX, Deribit, Bybit, Binance 等）在期权交易接口上的复杂异构性，通过统一的领域模型（Domain Model）和标准化的 API 接口，为上层交易策略（Market Maker, Arbitrage Bot）提供一站式的期权交易执行服务。

本系统基于 **Go (Golang)** 语言及其强大的并发特性开发，利用 **CCXT Go** 库作为底层连接器，通过自适应层（Adapter Layer）实现跨交易所的无缝对接。

---

## 2. 核心架构设计

系统采用典型的**分层架构 (Layered Architecture)**，自上而下分为：**业务意图层 (Intent Layer)**、**执行引擎层 (Execution Layer)**、**适配器层 (Adapter Layer)** 和 **基础设施层 (Infrastructure Layer)**。

```mermaid
graph TD
    A[策略/客户端 Strategy] -->|OrderIntent| B(执行引擎 ExecutionEngine)
    B -->|Normalize & Validate| C{适配器路由 AdapterRouter}
    
    subgraph Adapter Layer
        C -->|OKX| D[OKX Adapter]
        C -->|Deribit| E[Deribit Adapter]
        C -->|Bybit| F[Bybit Adapter]
    end
    
    subgraph CCXT Core
        D -->|CreateOrder| G[CCXT/OKX]
        E -->|CreateOrder| H[CCXT/Deribit]
        F -->|CreateOrder| I[CCXT/Bybit]
    end
    
    B -->|Persistence| J[(OrderRepository/DB)]
```

### 2.1 业务意图层 (Intent Layer)
该层定义了**标准化的输入模型**，完全解耦了上层策略与底层交易所的具体实现。
- **Core Entity**: `OrderIntent`
    - 包含：`Venue` (交易所), `Symbol` (统一格式), `Side` (方向), `Type` (类型), `Amount` (数量), `Price` (价格), `ClientId` (幂等ID)。
- **核心价值**：策略端无需关心每个交易所的 `clOrdId` 规则、价格精度、最小下单量等细节，只需表达“我要在 OKX 买入 1 个 BTC-Option”的意图即可。

### 2.2 执行引擎层 (Execution Engine)
这是系统的“大脑”，负责全生命周期的订单管理。
- **标准化 (Normalization)**: 
    - 自动补全 `ClientId`（UUID去横杠，适配由 OKX 等平台的严格格式要求）。
    - 价格/数量自动圆整 (`SmartRounding`)，基于交易所的 `TickSize` 和 `LotSize` 进行步进修正，杜绝 `Invalid Price Precision` 错误。
- **幂等性保障 (Idempotency)**: 
    - 基于 `ClientId` 实现“查询-保存”机制。重复提交相同的 `ClientId` 不会触发重复下单，而是直接返回已有订单状态。
- **智能确认 (Smart Confirmation)**: 
    - 下单后自动执行 `FetchOrder` 轮询（带有 Backoff 重试机制），确保返回给业务端的不仅仅是“发送成功”，而是确切的“已挂单(Open)”或“已成交(Filled)”状态。
- **并发批量执行 (Batch Execution)**:
    - 提供 `PlaceOrders` 接口，支持高并发批量下单，内部使用 `Goroutine` + `Semaphore` 控制并发度，防止触发交易所 Rate Limit。

### 2.3 适配器层 (Adapter Layer)
该层实现了**隔离与转换**，针对每个交易所的“脾气”进行特殊处理。
- **Interface**: `ExchangeAdapter` (Normalize, CreateOrder, FetchOrder, CancelOrder)
- **实现细节**:
    - **OKX Adapter**:
        - 强制 `tdMode: cross` (全仓模式) 以支持期权交易。
        - 处理 `clOrdId` 的特殊要求（无特殊字符）。
        - 异步化处理 HTTP 请求。
    - **Deribit Adapter**:
        - 处理特殊的 Symbol 格式。
        - 针对 `market` 单自动置 `price=0`。
    - **Bybit Adapter**:
        - 适配 V5 统一账户接口。
    
### 2.4 数据持久层 (Repository)
- **OrderRepository**: 负责记录每一笔订单的请求详情 (`RawRequest`)、交易所返回的原始响应 (`RawResponse`)、以及最新的状态 (`Status`)。
- **当前实现**: `MemoryRepo` (内存版) 用于高性能测试，易于扩展为 Postgres/MySQL 实现。

---

## 3. 关键技术细节与创新点

### 3.1 动态深度虚值搜索 (Dynamic Deep-OTM Discovery)
为了在无风险或极低风险的前提下测试实盘下单，系统内置了智能选约算法 `findSafeOptionSymbol`：
- **逻辑**：
    1.  扫描市场所有活跃 Option。
    2.  **筛选**：剩余期限 7-60 天（确保流动性且非临期风险）。
    3.  **筛选**：仅看涨期权 (Call)。
    4.  **价格筛选 (Cost Control)**：优先选择 USDT 报价的市场。如果是币本位，则通过 `FetchTicker` 实时询价，确保权利金 < $10 (或等值 ETH/BTC)。
    5.  **安全筛选 (Safety)**：强制选择行权价 > 现价 105% 的虚值合约。
- **价值**：极大降低了测试和验证成本，无需人工挑选合约。

### 3.2 智能精度修正 (Smart Rounding)
交易所对价格和数量的精度要求极为严苛。系统实现了自适应的精度算法：
- 支持 **Decimal Places** (如 4 位小数) 和 **Tick Size** (如 0.25) 两种模式。
- `smartRound(val, precision)` 函数自动判断精度类型并进行数学修正，减少因浮点数误差导致的 `Invalid Parameter` 拒绝。

### 3.3 严格的错误分类 (Error Classification)
系统将纷繁复杂的 CCXT 错误映射为统一的业务错误码：
- **NetworkError**: 只有在网络超时、连接中断时抛出（业务层可安全重试）。
- **LogicError**: 针对 `Insufficient Funds`, `Invalid Symbol`, `Order Not Found` 等业务逻辑错误（业务层不应重试，需人工介入）。
- **MarketNotSupported**: 精确识别交易所不支持的功能（如某些平台的 Market Order）。

### 3.4 鲁棒的生命周期状态机
订单状态流转清晰可追踪：
`New` -> `Normalized` -> `Submitted` -> `(Polling)` -> `Open/Filled` or `Rejected/Canceled`.
- 在 `Submit` 成功但 `Poll` 失败（如超时）的极端情况下，状态会降级为 `Unknown`，提示上层系统进行对账，绝不丢单。

---

## 4. 技术栈
- **语言**: Go (Golang) 1.20+
- **核心库**: 
    - `github.com/ccxt/ccxt/go/v4`: 跨交易所 API 调用的基石。
    - `github.com/google/uuid`: 生成全局唯一订单号。
- **测试框架**: Go Testing (`testing`) + Table-Driven 模式。

## 5. 预期交付物
1.  **PlaceOrder Engine**: 完整的 Go 源代码，包含 Engine, Adapters, Types。
2.  **Integration Test Suite**: 包含实盘/测试网的端对端集成测试代码。
3.  **Config Module**: `.env` 环境配置模板与加载器。

## 6. 总结
本系统通过高度抽象的架构设计，成功解决了期权交易中的多平台碎片化问题。其不仅是一个下单工具，更是一个具备**风控意识（OTM筛选）**、**鲁棒性（精度修正/幂等/重试）**和**高性能（并发/异步）**的专业级交易基础设施底座。
