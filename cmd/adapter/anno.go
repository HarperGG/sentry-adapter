package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"regexp"
	"strings"
	"time"

	"sentry-adapter/internal/agentos"
	"sentry-adapter/internal/config"
	"sentry-adapter/internal/dingtalk"
	"sentry-adapter/internal/sentry"
)

var (
	annoPrefix   = regexp.MustCompile(`(?i)^(?:@智驾小助手[\s　]*)?/anno(?:[\s　]+|$)`)
	datasetLabel = regexp.MustCompile(`(?i)(?:数据集\s*(?:id|编号)?|\bdataset[_ ]?id)\s*[:：=]?\s*([a-z0-9][a-z0-9_-]*)?`)
)

type annoResponse struct {
	Status          string `json:"analysis_status"`
	Basis           string `json:"analysis_basis"`
	Category        string `json:"category"`
	Analysis        string `json:"analysis"`
	Confidence      string `json:"confidence"`
	ConfidenceScore *int   `json:"confidence_score"`
	SentryURL       string `json:"sentry_url,omitempty"`
	NextStep        string `json:"next_step,omitempty"`
	Reply           string `json:"reply"`
}

func annoHandler(cfg config.Config, agent *agentos.Client, sc *sentry.Client, logger *slog.Logger) http.HandlerFunc {
	// Bound simultaneous long-lived requests independently of webhook workers.
	slots := make(chan struct{}, 8)
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		fail := func(status int, message string) {
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": message})
		}
		if mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mediaType != "application/json" {
			fail(http.StatusUnsupportedMediaType, "请使用 application/json")
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 16<<10))
		if err != nil {
			fail(http.StatusRequestEntityTooLarge, "请求体无效或超过 16 KiB")
			return
		}
		var input struct {
			Content string `json:"content"`
		}
		if json.Unmarshal(body, &input) != nil {
			fail(http.StatusBadRequest, "请提供 JSON 格式的 content 字符串")
			return
		}
		question := strings.TrimSpace(annoPrefix.ReplaceAllString(strings.TrimSpace(input.Content), ""))
		if question == "" {
			fail(http.StatusBadRequest, "请在 /anno 后描述问题")
			return
		}
		var datasetID string
		for _, match := range datasetLabel.FindAllStringSubmatch(question, -1) {
			if match[1] == "" {
				continue
			}
			if datasetID != "" && datasetID != match[1] {
				fail(http.StatusBadRequest, "请每次只查询一个数据集")
				return
			}
			datasetID = match[1]
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			fail(http.StatusTooManyRequests, "分析请求较多，请稍后再试")
			return
		}

		// The server's default 5s write deadline is for short webhook requests.
		ctx, cancel := context.WithTimeout(r.Context(), agentos.AnalysisTimeout)
		defer cancel()
		deadline, _ := ctx.Deadline()
		if err := http.NewResponseController(w).SetWriteDeadline(deadline.Add(5 * time.Second)); err != nil && !errors.Is(err, http.ErrNotSupported) {
			fail(http.StatusInternalServerError, "无法设置请求期限")
			return
		}
		report, err := agent.AnalyzeAnno(ctx, cfg.SentryOrg, cfg.AnnoAllowedProjects, question, datasetID)
		var link string
		// Reports produced before analysis_basis was introduced have an empty basis.
		if err == nil && (report.AnalysisBasis == "" || report.AnalysisBasis == "sentry") && report.Notifiable() {
			link, err = sc.VerifyAnnoMatch(ctx, cfg.SentryOrg, cfg.AnnoAllowedProjects, report.MatchedIssueID, report.MatchedEventID, datasetID)
		}
		switch {
		case errors.Is(ctx.Err(), context.Canceled):
			return
		case errors.Is(ctx.Err(), context.DeadlineExceeded), errors.Is(err, context.DeadlineExceeded):
			fail(http.StatusGatewayTimeout, "分析超时，请稍后重试")
			return
		case err != nil || report.AnalysisStatus == "分析失败":
			logger.Warn("anno analysis failed", "status", report.AnalysisStatus, "error", err)
			fail(http.StatusBadGateway, "分析或 Sentry 核验失败，请稍后重试")
			return
		}
		_ = json.NewEncoder(w).Encode(annoResult(question, report, link))
	}
}

func annoResult(question string, report agentos.AnnoReport, link string) annoResponse {
	var step string
	if steps := report.Recommendations.VerificationSteps; len(steps) > 0 {
		step = dingtalk.PlainText(steps[0])
	}
	var result annoResponse
	switch {
	case link != "":
		result = annoResponse{
			Status: report.AnalysisStatus, Basis: "sentry", SentryURL: link,
			Category: dingtalk.PlainText(report.RootCause.Category), Analysis: dingtalk.PlainText(report.RootCause.Conclusion),
			Confidence: report.RootCause.Confidence, ConfidenceScore: report.RootCause.ConfidenceScore, NextStep: step,
		}
	case report.DescriptionOnly() && step != "":
		result = descriptionResult(report.RootCause.Category, dingtalk.PlainText(report.RootCause.Conclusion), step)
	case report.AnalysisBasis == "insufficient" && report.AnalysisStatus == "信息不足" && report.NoEvent():
		result = insufficientResult(step)
	default:
		// Never reuse a rejected match's conclusion, confidence or verification steps.
		result = directionFromQuestion(question)
		if result.Basis == "insufficient" && report.AnalysisBasis == "" && report.AnalysisStatus == "信息不足" && report.NoEvent() && step != "" {
			result.NextStep = step
		}
	}
	if result.Basis == "description" {
		result.Reply = "初判方向：" + result.Category + "（仅依据描述）\n"
	} else if result.Basis == "sentry" && result.Category != "无法判定" {
		result.Reply = "问题类型：" + result.Category + "\n"
	}
	result.Reply += "分析：" + result.Analysis + "\n置信度：" + result.Confidence
	if result.ConfidenceScore != nil {
		result.Reply += fmt.Sprintf("（%d/100）", *result.ConfidenceScore)
	}
	if result.NextStep != "" {
		result.Reply += "\n下一步：" + result.NextStep
	}
	if link != "" {
		result.Reply += "\nSentry：" + link
	}
	return result
}
