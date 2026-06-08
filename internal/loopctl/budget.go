package loopctl

import (
	"fmt"
	"time"
)

// BudgetController 管理 wall-clock 与 token 双预算。
type BudgetController struct {
	WallClockTimeout int // 秒
	TokenBudget      int
	startTime        time.Time
	TokensUsed       int
}

// NewBudgetController 默认 wall_clock_timeout=60s, token_budget=150000（与 Python 一致）。
func NewBudgetController(wallClockTimeout, tokenBudget int) *BudgetController {
	return &BudgetController{
		WallClockTimeout: wallClockTimeout,
		TokenBudget:      tokenBudget,
		startTime:        time.Now(),
	}
}

// CheckTimeout 检查是否超过 wall-clock 预算。
func (b *BudgetController) CheckTimeout() (bool, string) {
	elapsed := time.Since(b.startTime).Seconds()
	if elapsed > float64(b.WallClockTimeout) {
		return true, fmt.Sprintf("Wall-clock timeout (%.1fs > %ds)", elapsed, b.WallClockTimeout)
	}
	return false, ""
}

// CheckTokenBudget 检查 token 是否超预算（同时记录 TokensUsed）。
func (b *BudgetController) CheckTokenBudget(currentTokens int) (bool, string) {
	b.TokensUsed = currentTokens
	if currentTokens > b.TokenBudget {
		return true, fmt.Sprintf("Token budget exceeded (%d > %d)", currentTokens, b.TokenBudget)
	}
	return false, ""
}
