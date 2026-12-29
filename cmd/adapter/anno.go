package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"regexp"
	"slices"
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
		projects := annoProjects(question, cfg.AnnoAllowedProjects)
		var candidates []sentry.AnnoCandidate
		if datasetID != "" && directionFromQuestion(question).Category == "平台或接口" {
			searchCtx, stop := context.WithTimeout(ctx, 15*time.Second)
			var searchErr error
			candidates, searchErr = sc.FindAnnoErrors(searchCtx, cfg.SentryOrg, projects, datasetID)
			stop()
			if searchErr != nil {
				// Transport errors can include the dataset query in their URL.
				var apiErr *sentry.APIError
				var status int
				if errors.As(searchErr, &apiErr) {
					status = apiErr.Status
				}
				logger.Warn("anno Sentry search incomplete", "http_status", status, "timeout", errors.Is(searchErr, context.DeadlineExceeded))
			}
			logger.Info("anno Sentry search", "projects", projects, "candidates", len(candidates))
		}
		report, err := agent.AnalyzeAnno(ctx, cfg.SentryOrg, projects, question, datasetID, candidates)
		var link string
		// Reports produced before analysis_basis was introduced have an empty basis.
		if err == nil && (report.AnalysisBasis == "" || report.AnalysisBasis == "sentry") && report.Notifiable() {
			if len(candidates) == 0 || slices.ContainsFunc(candidates, func(c sentry.AnnoCandidate) bool {
				return c.Matches(report.MatchedIssueID, report.MatchedEventID)
			}) {
				link, err = sc.VerifyAnnoMatch(ctx, cfg.SentryOrg, projects, report.MatchedIssueID, report.MatchedEventID, datasetID)
			}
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
		result := annoResult(question, report, link)
		logger.Info("anno analysis complete", "agent_basis", report.AnalysisBasis, "basis", result.Basis, "candidates", len(candidates))
		_ = json.NewEncoder(w).Encode(result)
	}
}

// An explicit environment may narrow the configured scope, never expand it.
func annoProjects(question string, allowed []string) []string {
	var project string
	switch {
	case strings.Contains(question, "预发"):
		project = "anno-pre"
	case strings.Contains(question, "测试环境") || strings.Contains(question, "测试平台"):
		project = "anno-seg-test"
	case strings.Contains(question, "生产环境") || strings.Contains(question, "生产平台") || strings.Contains(question, "线上环境"):
		project = "anno-dev"
	default:
		return allowed
	}
	if slices.Contains(allowed, project) {
		return []string{project}
	}
	return []string{}
}

func annoResult(question string, report agentos.AnnoReport, link string) annoResponse {
	steps := report.Recommendations.VerificationSteps
	var step string
	if len(steps) > 0 {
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
	case report.CodeOnly() && step != "":
		result = descriptionResult(report.RootCause.Category, dingtalk.PlainText(report.RootCause.Conclusion), step)
		result.Basis = "code"
	case report.AnalysisBasis == "insufficient" && report.AnalysisStatus == "信息不足" && report.NoEvent():
		result = insufficientResult(step)
	default:
		// Never reuse a rejected match's conclusion, confidence or verification steps.
		steps = nil
		result = directionFromQuestion(question)
		if result.Basis == "insufficient" && report.AnalysisBasis == "" && report.AnalysisStatus == "信息不足" && report.NoEvent() && step != "" {
			result.NextStep = step
		}
	}
	if len(steps) == 0 && result.NextStep != "" {
		steps = []string{result.NextStep}
	}
	result.Reply = result.markdownReply(steps)
	return result
}
