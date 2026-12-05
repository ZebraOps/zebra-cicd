package service

import (
	"sort"
	"strings"
	"time"

	"github.com/ZebraOps/zebra-cicd/internal/model"
	"gorm.io/gorm"
)

// DeployStatService 发布统计。
//
// 为什么单独做接口而不是前端聚合：前端只能拿到「当前这一页」的任务，
// 数据一多就不准（首页的 7 天图原来是聚合最近 100 条，超过 100 条就失真）。
type DeployStatService struct {
	db *gorm.DB
}

func NewDeployStatService(db *gorm.DB) *DeployStatService {
	return &DeployStatService{db: db}
}

// DailyStat 单日统计
type DailyStat struct {
	Date    string `json:"date"` // YYYY-MM-DD
	Total   int64  `json:"total"`
	Success int64  `json:"success"`
	Failed  int64  `json:"failed"`
	Running int64  `json:"running"`
}

// DeployStats 汇总结果
type DeployStats struct {
	Days      []DailyStat `json:"days"`
	Total     int64       `json:"total"`
	Success   int64       `json:"success"`
	Failed    int64       `json:"failed"`
	Running   int64       `json:"running"`
	Operator  string      `json:"operator,omitempty"`
	Truncated bool        `json:"truncated"`
	// FailReasons 失败原因 TOP5（按次数降序）。
	// 问「失败原因是什么」时直接给结论，别让模型再翻一遍任务列表。
	FailReasons []FailReason `json:"fail_reasons"`
	// FailReasonsCovered TOP10 覆盖的失败次数（判断「原因是否已解释完」用）
	FailReasonsCovered int64 `json:"fail_reasons_covered"`
}

// FailReason 一种失败原因及其次数
type FailReason struct {
	Reason string `json:"reason"`
	Count  int64  `json:"count"`
}

// Stats 按天统计发布任务。operator 非空时只统计该发起人。
func (s *DeployStatService) Stats(days int, operator string) (*DeployStats, error) {
	if days <= 0 || days > 90 {
		days = 7
	}
	now := time.Now()
	start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()).AddDate(0, 0, -(days - 1))

	byDay := map[string]*DailyStat{}
	out := &DeployStats{Operator: operator, Days: make([]DailyStat, 0, days)}

	// 失败原因聚合：同一条 message 会重复很多次（同一个坏分支反复试），按原因归并更有用
	{
		var fails []model.DeployTask
		fq := s.db.Model(&model.DeployTask{}).Where("created_at >= ? AND status IN ?", start, []string{"FAILED", "CANCELLED"})
		if operator != "" {
			fq = fq.Where(`"operator" = ?`, operator)
		}
		if err := fq.Select("message").Find(&fails).Error; err == nil {
			cnt := map[string]int64{}
			for _, f := range fails {
				r := strings.TrimSpace(f.Message)
				if r == "" {
					r = "（无失败说明）"
				}
				if len([]rune(r)) > 80 {
					r = string([]rune(r)[:80])
				}
				cnt[r]++
			}
			for k, v := range cnt {
				out.FailReasons = append(out.FailReasons, FailReason{Reason: k, Count: v})
			}
			sort.Slice(out.FailReasons, func(i, j int) bool { return out.FailReasons[i].Count > out.FailReasons[j].Count })
			for _, fr := range out.FailReasons {
				out.FailReasonsCovered += fr.Count
			}
			// TOP10 比 TOP5 更完整：失败原因常常长尾，只给前 5 会让「失败 26 次」和
			// 「原因只解释 14 次」对不上，读的人以为还有隐藏问题。
			if len(out.FailReasons) > 10 {
				out.FailReasons = out.FailReasons[:10]
			}
		}
	}
	q := s.db.Model(&model.DeployTask{}).Where("created_at >= ?", start)
	if operator != "" {
		q = q.Where(`"operator" = ?`, operator)
	}

	var rows []model.DeployTask
	if err := q.Select("created_at", "status").Find(&rows).Error; err != nil {
		return nil, err
	}

	for i := 0; i < days; i++ {
		d := start.AddDate(0, 0, i).Format("2006-01-02")
		byDay[d] = &DailyStat{Date: d}
		out.Days = append(out.Days, DailyStat{Date: d})
		out.Days[len(out.Days)-1] = DailyStat{Date: d}
	}
	// 用 map 累加，最后按天序输出
	acc := map[string]*DailyStat{}
	for k := range byDay {
		acc[k] = &DailyStat{Date: k}
	}
	for i := range rows {
		t := &rows[i]
		d := t.CreatedAt.Format("2006-01-02")
		st, ok := acc[d]
		if !ok {
			continue
		}
		st.Total++
		switch t.Status {
		case "SUCCESS":
			st.Success++
		case "FAILED", "CANCELLED":
			st.Failed++
		default:
			st.Running++
		}
		out.Total++
		switch t.Status {
		case "SUCCESS":
			out.Success++
		case "FAILED", "CANCELLED":
			out.Failed++
		default:
			out.Running++
		}
	}
	out.Days = make([]DailyStat, 0, days)
	for i := 0; i < days; i++ {
		d := start.AddDate(0, 0, i).Format("2006-01-02")
		out.Days = append(out.Days, *acc[d])
	}
	return out, nil
}

// OperatorSummary 按发起人聚合（近 N 天），用于「谁发得多、谁失败多」
type OperatorSummary struct {
	Operator string `json:"operator"`
	Total    int64  `json:"total"`
	Success  int64  `json:"success"`
	Failed   int64  `json:"failed"`
}

// ByOperator 近 N 天按发起人统计
func (s *DeployStatService) ByOperator(days int) ([]OperatorSummary, error) {
	if days <= 0 || days > 90 {
		days = 7
	}
	now := time.Now()
	start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()).AddDate(0, 0, -(days - 1))

	var out []OperatorSummary
	err := s.db.Model(&model.DeployTask{}).
		Select(`COALESCE(NULLIF("operator", ''), '（未记录）') AS operator,
			COUNT(*) AS total,
			SUM(CASE WHEN status = 'SUCCESS' THEN 1 ELSE 0 END) AS success,
			SUM(CASE WHEN status IN ('FAILED','CANCELLED') THEN 1 ELSE 0 END) AS failed`).
		Where("created_at >= ?", start).
		Group("operator").
		Order("total DESC").
		Scan(&out).Error
	return out, err
}
