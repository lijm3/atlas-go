package loopctl

import (
	"fmt"
	"strings"
)

// ProgressTracker 检测多轮工具执行是否有实质进展。
type ProgressTracker struct {
	WindowSize          int
	SimilarityThreshold float64
	resultHistory       []string // 上限 WindowSize（对应 Python deque(maxlen=window)）
}

// NewProgressTracker 默认 window_size=3, similarity_threshold=0.9（与 Python 一致）。
func NewProgressTracker(windowSize int, similarityThreshold float64) *ProgressTracker {
	return &ProgressTracker{WindowSize: windowSize, SimilarityThreshold: similarityThreshold}
}

// extractKeyInfo 从工具结果提取关键摘要（规范化空白 + 截前 200 字符），
// 避免直接比较超长原文。多个结果用 "|" 连接。
func (p *ProgressTracker) extractKeyInfo(results []map[string]interface{}) string {
	parts := make([]string, 0, len(results))
	for _, item := range results {
		content := toStr(item["content"])
		compact := strings.Join(strings.Fields(content), " ")
		// 按 rune（字符）截前 200，与 Python str[:200] 一致（中文安全）。
		if r := []rune(compact); len(r) > 200 {
			compact = string(r[:200])
		}
		parts = append(parts, compact)
	}
	return strings.Join(parts, "|")
}

// toStr 复刻 Python str(item.get("content", ""))：缺失为 ""，非字符串按通用格式。
func toStr(v interface{}) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprintf("%v", v)
}

// similarityRatio 基于空白分词的 token 集合 Jaccard 相似度。
func similarityRatio(left, right string) float64 {
	if left == "" && right == "" {
		return 1.0
	}
	if left == "" || right == "" {
		return 0.0
	}
	leftTokens := toSet(strings.Fields(left))
	rightTokens := toSet(strings.Fields(right))
	if len(leftTokens) == 0 && len(rightTokens) == 0 {
		return 1.0
	}
	inter := 0
	for t := range leftTokens {
		if rightTokens[t] {
			inter++
		}
	}
	union := len(leftTokens) + len(rightTokens) - inter
	if union == 0 {
		union = 1
	}
	return float64(inter) / float64(union)
}

func toSet(tokens []string) map[string]bool {
	s := make(map[string]bool, len(tokens))
	for _, t := range tokens {
		s[t] = true
	}
	return s
}

// AddResult 记录本轮结果并判断是否“无进展”。
// 窗口未满时返回 false；窗口内相邻轮相似度均值 >= 阈值则判无进展。
func (p *ProgressTracker) AddResult(results []map[string]interface{}) bool {
	summary := p.extractKeyInfo(results)
	p.resultHistory = append(p.resultHistory, summary)
	if maxLen := p.WindowSize; len(p.resultHistory) > maxLen {
		p.resultHistory = p.resultHistory[len(p.resultHistory)-maxLen:]
	}
	if len(p.resultHistory) < p.WindowSize {
		return false
	}
	var sims []float64
	for i := 1; i < len(p.resultHistory); i++ {
		sims = append(sims, similarityRatio(p.resultHistory[i-1], p.resultHistory[i]))
	}
	if len(sims) == 0 {
		return false
	}
	sum := 0.0
	for _, s := range sims {
		sum += s
	}
	return sum/float64(len(sims)) >= p.SimilarityThreshold
}
