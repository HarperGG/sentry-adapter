package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"sentry-adapter/internal/agentos"
	"sentry-adapter/internal/config"
	"sentry-adapter/internal/sentry"
)

const annoQuestion = "预发环境，腾讯云，Driving_Lidar_seg，数据集ID：181238-abc，卡在质检后自动检查中，不会流转了，辛苦看下什么问题？"
const annoEvent = "1234567890abcdef1234567890abcdef"
const annoReport = `{"feedback_type":"platform_bug","analysis_status":"部分完成",
"feedback_summary":{"description":"质检后未流转"},
"matched_issue_id":"42","matched_event_id":"` + annoEvent + `",
"root_cause":{"conclusion":"检查请求超时 @所有人 https://fake.invalid","category":"无法判定","confidence":"中","confidence_score":60},
"evidence":[{"observation":"请求超时","reference":"` + annoEvent + `"}],
"recommendations":{"verification_steps":["核查自动检查服务日志"]},
"links":{"sentry_issue":"https://fake.invalid/issues/1/"}}`

func newAnnoTestHandler(t *testing.T, upstream http.HandlerFunc, projects ...string) http.HandlerFunc {
	t.Helper()
	return newLoggedAnnoTestHandler(t, io.Discard, upstream, projects...)
}

func newLoggedAnnoTestHandler(t *testing.T, logs io.Writer, upstream http.HandlerFunc, projects ...string) http.HandlerFunc {
	t.Helper()
	server := httptest.NewServer(upstream)
	t.Cleanup(server.Close)
	agent, err := agentos.New(server.URL, "200004", "adapter", "agent-key")
	if err != nil {
		t.Fatal(err)
	}
	sc, err := sentry.New(server.URL, "sentry-key")
	if err != nil {
		t.Fatal(err)
	}
	if len(projects) == 0 {
		projects = []string{"anno-pre"}
	}
	cfg := config.Config{SentryOrg: "sentry", AnnoAllowedProjects: projects}
	return annoHandler(cfg, agent, sc, slog.New(slog.NewJSONHandler(logs, nil)))
}

func annoRequest(body string) *http.Request {
	req := httptest.NewRequest("POST", "/api/v1/anno/analyze", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	return req
}

func TestAnnoSync(t *testing.T) {
	const session = `{"code":"0000","data":{"sessionId":"new-session"}}`
	handler := newAnnoTestHandler(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			var input map[string]string
			if json.NewDecoder(r.Body).Decode(&input) != nil || input["agentId"] != "200004" || r.Header.Get("Authorization") != "Bearer agent-key" {
				t.Error("unexpected AgentOS request")
			}
			switch r.URL.Path {
			case "/create_session":
				fmt.Fprint(w, session)
			case "/chat_stream":
				if input["sessionId"] != "new-session" || strings.Contains(input["message"], "@智驾小助手") {
					t.Error("unexpected session or unstripped command")
				}
				for _, want := range []string{annoQuestion, `"dataset_id":"181238-abc"`, `"allowed_projects":["anno-pre"]`, "sentry_list_issues", "matched_event_id", "\nsupports_code_basis=true\n", "git-pull-branch"} {
					if !strings.Contains(input["message"], want) {
						t.Errorf("missing prompt field %s", want)
					}
				}
				w.Header().Set("Content-Type", "text/event-stream")
				frame, _ := json.Marshal(map[string]string{"type": "text", "content": annoReport})
				fmt.Fprintf(w, "data: %s\n\n", frame)
				w.(http.Flusher).Flush()
				// Wait longer than the HTTP server write timeout before completion.
				time.Sleep(150 * time.Millisecond)
				fmt.Fprint(w, "data: {\"type\":\"done\",\"reason\":\"completed\"}\n\n")
			default:
				t.Error("unexpected AgentOS path")
			}
			return
		}
		if r.Header.Get("Authorization") != "Bearer sentry-key" {
			t.Error("missing Sentry authentication")
		}
		switch r.URL.Path {
		case "/api/0/organizations/sentry/issues/42/":
			fmt.Fprint(w, `{"id":"42","issueCategory":"error","project":{"slug":"anno-pre"}}`)
		case "/api/0/organizations/sentry/issues/42/events/" + annoEvent + "/":
			fmt.Fprint(w, `{"eventID":"`+annoEvent+`","contexts":{"annotation_task":{"datasetId":"181238-abc"}}}`)
		default:
			t.Error("unexpected Sentry path")
		}
	})
	api := httptest.NewUnstartedServer(handler)
	api.Config.WriteTimeout = 50 * time.Millisecond
	api.Start()
	defer api.Close()
	req, err := http.NewRequest(http.MethodPost, api.URL+"/api/v1/anno/analyze", strings.NewReader(`{"content":"@智驾小助手 /anno `+annoQuestion+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	start := time.Now()
	resp, err := api.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var got annoResponse
	if resp.StatusCode != 200 || time.Since(start) < 150*time.Millisecond || json.NewDecoder(resp.Body).Decode(&got) != nil {
		t.Fatalf("unexpected synchronous response: %d", resp.StatusCode)
	}
	if got.Basis != "sentry" || got.Confidence != "中" || got.ConfidenceScore == nil || *got.ConfidenceScore != 60 ||
		!strings.HasSuffix(got.SentryURL, "/organizations/sentry/issues/42/") || !strings.HasSuffix(got.Reply, "\n\n[查看 Sentry 异常]("+got.SentryURL+")") ||
		!strings.Contains(got.Reply, "检查请求超时") || strings.Contains(got.Reply, "fake.invalid") || strings.Contains(got.Reply, "@") {
		t.Fatalf("invalid reply: %+v", got)
	}
}

func TestAnnoPageErrorSearch(t *testing.T) {
	const question = "Road_3D, 数据集id: 437110, 页面报错：标注数据保存失败，道路场景 没有选值"
	const event = `{"type":"error","eventID":"` + annoEvent + `","platform":"javascript","metadata":{"type":"Error","value":"道路场景 没有选值"},"tags":[{"key":"dataset_id","value":"437110"},{"key":"task_type","value":"Road_3D"}],"user":{"name":"private_user"}}`
	for _, mode := range []string{"match", "invalid selection", "unavailable"} {
		t.Run(mode, func(t *testing.T) {
			handler := newAnnoTestHandler(t, func(w http.ResponseWriter, r *http.Request) {
				q := r.URL.Query()
				switch r.URL.Path {
				case "/api/0/organizations/sentry/issues/":
					if q.Get("query") != "project:[anno-pre,anno-dev] dataset_id:437110" || q.Get("statsPeriod") != "7d" || r.Header.Get("Authorization") != "Bearer sentry-key" {
						t.Error("incorrect Sentry lookup")
					}
					if mode == "unavailable" {
						w.WriteHeader(http.StatusGatewayTimeout)
						return
					}
					fmt.Fprint(w, `[{"id":"1","project":{"slug":"other"}},{"id":"42","project":{"slug":"anno-dev"}}]`)
				case "/api/0/organizations/sentry/issues/42/events/":
					if q.Get("query") != "dataset_id:437110" || q.Get("statsPeriod") != "7d" || q.Get("full") != "true" {
						t.Error("missing event filter")
					}
					wrong := strings.NewReplacer(annoEvent, strings.Repeat("b", 32), "437110", "4371100", "道路场景", "其他场景").Replace(event)
					fmt.Fprintf(w, "[%s,%s]", wrong, event)
				case "/create_session":
					fmt.Fprint(w, `{"code":"0000","data":{"sessionId":"session"}}`)
				case "/chat_stream":
					var body map[string]string
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Error(err)
					}
					msg := body["message"]
					report := strings.NewReplacer(`"feedback_type"`, `"analysis_basis":"sentry","feedback_type"`, "检查请求超时", "校验未通过", "请求超时", "道路场景 没有选值").Replace(annoReport)
					if mode == "unavailable" {
						if !strings.Contains(msg, "statsPeriod=7d") {
							t.Error("missing seven-day Sentry search window in fallback prompt")
						}
						if strings.Contains(msg, "sentry_candidates=") {
							t.Error("unexpected candidates")
						}
						report = `{"analysis_status":"信息不足","root_cause":{"confidence":"未知"}}`
					} else {
						for _, want := range []string{"sentry_candidates=", `"event_id":"` + annoEvent + `"`, `"issue_id":"42"`, `"exception_value":"道路场景 没有选值"`, `"task_type":"Road_3D"`} {
							if !strings.Contains(msg, want) {
								t.Errorf("missing %q", want)
							}
						}
						if strings.Contains(msg, "private_user") || strings.Contains(msg, "其他场景") {
							t.Error("leaked user data or another dataset")
						}
						if mode == "invalid selection" {
							report = strings.ReplaceAll(report, annoEvent, strings.Repeat("c", 32))
						}
					}
					frame, _ := json.Marshal(map[string]string{"type": "text", "content": report})
					fmt.Fprintf(w, "data: %s\n\ndata: {\"type\":\"done\",\"reason\":\"completed\"}\n\n", frame)
				case "/api/0/organizations/sentry/issues/42/":
					fmt.Fprint(w, `{"id":"42","project":{"slug":"anno-dev"}}`)
				case "/api/0/organizations/sentry/issues/42/events/" + annoEvent + "/":
					fmt.Fprint(w, event)
				default:
					t.Errorf("unexpected path %s", r.URL.Path)
				}
			}, "anno-pre", "anno-dev")
			w := httptest.NewRecorder()
			handler(w, annoRequest(`{"content":"`+question+`"}`))
			var got annoResponse
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil {
				t.Fatalf("unexpected response %s", w.Body.String())
			}
			if mode == "match" {
				if got.Basis != "sentry" || !strings.HasSuffix(got.SentryURL, "/issues/42/") || strings.Contains(got.Reply, "仅依据描述") {
					t.Fatalf("missing verified event %+v", got)
				}
			} else if got.Basis != "description" || got.SentryURL != "" || got.Category != "平台或接口" || strings.Contains(got.Reply, "校验未通过") {
				t.Fatalf("unsafe fallback %+v", got)
			}
		})
	}
}

func TestAnnoProjectScope(t *testing.T) {
	if len(annoProjects("生产环境，保存失败", []string{"anno-pre"})) != 0 {
		t.Error("searched outside requested environment")
	}
	if got := annoProjects("预发环境，保存失败", []string{"anno-pre", "anno-dev"}); len(got) != 1 || got[0] != "anno-pre" {
		t.Errorf("unexpected projects %v", got)
	}
}

func TestAnnoInput(t *testing.T) {
	handler := annoHandler(config.Config{}, nil, nil, nil)
	for _, tc := range []struct {
		body, media string
		status      int
	}{
		{`{"content":"test"}`, "text/plain", 415},
		{`{}`, "application/json", 400},
		{`{"content":" /anno "}`, "application/json", 400},
		{`{"content":"x"}{}`, "application/json", 400},
		{`{"content":"dataset_id=a-1，数据集ID：a-2"}`, "application/json", 400},
		{strings.Repeat("x", 16385), "application/json", 413},
	} {
		r := annoRequest(tc.body)
		r.Header.Set("Content-Type", tc.media)
		w := httptest.NewRecorder()
		handler(w, r)
		var response map[string]string
		if w.Code != tc.status || json.Unmarshal(w.Body.Bytes(), &response) != nil || response["reply"] == "" || response["error"] == "" {
			t.Errorf("got %d, want %d", w.Code, tc.status)
		}
	}
}

func TestAnnoDiagnosticsAndReply(t *testing.T) {
	const done = "data: {\"type\":\"done\",\"reason\":\"completed\"}\n\n"
	for _, tc := range []struct {
		name, text, ending, reason string
	}{
		{"prose", "private_text\n" + `{"analysis_status":"信息不足"}` + "\n仅供参考。", done, ""},
		{"empty", "", done, "empty AgentOS assistant text"},
		{"truncated", `{"private_text":`, done, "truncated AgentOS report JSON"},
		{"invalid", `{"private_text":!}`, done, "invalid AgentOS report JSON at byte"},
		{"incomplete stream", annoReport, "", "stream ended before completion"},
		{"upstream failure", "", "event:error\ndata:{}\n\n", "stream reported an error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs strings.Builder
			handler := newLoggedAnnoTestHandler(t, &logs, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/create_session":
					fmt.Fprint(w, `{"code":"0000","data":{"sessionId":"trace-23"}}`)
				case "/chat_stream":
					frame, _ := json.Marshal(map[string]string{"type": "text", "content": tc.text})
					fmt.Fprint(w, "event:tool_end\ndata:{\"content\":\"private_tool\"}\n\n")
					fmt.Fprintf(w, "data: %s\n\n%s", frame, tc.ending)
				default:
					t.Error("unexpected upstream request")
				}
			})
			w := httptest.NewRecorder()
			handler(w, annoRequest(`{"content":"private_question"}`))
			var got annoResponse
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Reply == "" || got.SentryURL != "" {
				t.Fatalf("missing bot response %d %s", w.Code, w.Body.String())
			}
			var entry map[string]any
			if json.Unmarshal([]byte(logs.String()), &entry) != nil || entry["agentos_session_id"] != "trace-23" ||
				entry["reply_bytes"] != float64(len(tc.text)) || entry["duration_ms"] == nil || entry["agentos_ms"] == nil {
				t.Fatalf("missing diagnostics: %s", logs.String())
			}
			if tc.reason == "" {
				if got.Status != "信息不足" || entry["msg"] != "anno analysis complete" {
					t.Fatal("valid report with prose was rejected")
				}
			} else if got.Status != "分析失败" || !strings.Contains(got.Reply, "稍后重试") ||
				entry["stage"] != "agentos" || !strings.Contains(logs.String(), tc.reason) {
				t.Fatalf("unexpected failure: %s %s", w.Body.String(), logs.String())
			}
			if strings.Contains(w.Body.String()+logs.String(), "private_") || strings.Contains(w.Body.String(), "trace-23") {
				t.Fatal("leaked private input, tool output, or session")
			}
		})
	}
}

func TestAnnoUnverifiedAndFailedAnalysis(t *testing.T) {
	for _, tc := range []struct {
		name, report, project, dataset string
		basis                          string
	}{
		{"no match", `{"analysis_status":"信息不足","root_cause":{"confidence":"未知","conclusion":"未找到对应的检查记录"},"recommendations":{"verification_steps":["请提供发生时间"]}}`, "", "", "insufficient"},
		{"wrong project", annoReport, "anno-dev", "181238-abc", "insufficient"},
		{"wrong dataset", annoReport, "anno-pre", "181238", "insufficient"},
		{"invalid report", `{}`, "", "", "failed"},
		{"inconsistent confidence", strings.Replace(annoReport, "60", "90", 1), "", "", "failed"},
		{"failed", `{"analysis_status":"分析失败"}`, "", "", "failed"},
		{"verification failed", annoReport, "unavailable", "", "failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handler := newAnnoTestHandler(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/create_session":
					fmt.Fprint(w, `{"code":"0000","data":{"sessionId":"one"}}`)
				case "/chat_stream":
					frame, _ := json.Marshal(map[string]string{"type": "text", "content": tc.report})
					fmt.Fprintf(w, "data: %s\n\ndata: {\"type\":\"done\",\"reason\":\"completed\"}\n\n", frame)
				case "/api/0/organizations/sentry/issues/42/":
					if tc.project == "unavailable" {
						w.WriteHeader(http.StatusServiceUnavailable)
						return
					}
					fmt.Fprintf(w, `{"id":"42","project":{"slug":%q}}`, tc.project)
				case "/api/0/organizations/sentry/issues/42/events/" + annoEvent + "/":
					if tc.project != "anno-pre" {
						t.Error("read event outside scope")
					}
					fmt.Fprintf(w, `{"eventID":"%s","tags":[{"key":"dataset_id","value":%q}]}`, annoEvent, tc.dataset)
				default:
					t.Error("unexpected upstream request")
				}
			})
			w := httptest.NewRecorder()
			handler(w, annoRequest(`{"content":"数据集ID：181238-abc，麻烦帮忙看一下"}`))
			var got annoResponse
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.SentryURL != "" || got.ConfidenceScore != nil || strings.Contains(w.Body.String(), "检查请求超时") {
				t.Fatalf("unexpected response %d %s", w.Code, w.Body.String())
			}
			if got.Basis != tc.basis || got.Confidence != "未知" || got.Reply == "" {
				t.Fatalf("missing fallback %s", w.Body.String())
			}
			if tc.basis == "failed" {
				if got.Status != "分析失败" || !strings.Contains(got.Reply, "稍后重试") {
					t.Fatalf("missing failure notice %s", w.Body.String())
				}
				return
			}
			if got.Status != "信息不足" || got.NextStep == "" {
				t.Fatalf("missing fallback %s", w.Body.String())
			}
			if tc.name == "no match" && (got.Basis != "insufficient" || got.NextStep != "请提供发生时间") {
				t.Fatalf("lost useful clarification: %s", w.Body.String())
			}
		})
	}
}

const settlementQuestion = "火山云，生产环境，PSD_3D，数据集ID：PSD_3D_20261221155440013_1，标注结算和扣罚已经配置，但结算状态显示结算失败，辛苦看下什么问题"

func TestAnnoDescriptionOnly(t *testing.T) {
	const report = `{"feedback_type":"platform_bug","analysis_status":"部分完成","analysis_basis":"description",
	"feedback_summary":{"description":"配置后仍显示结算失败"},"matched_issue_id":null,"matched_event_id":null,
	"root_cause":{"category":"业务结算","conclusion":"已配置不代表本批次命中了规则，平台故障仍需核实。","confidence":"低","confidence_score":30},
	"evidence":[],"recommendations":{"verification_steps":["核对这次结算使用的规则版本和失败明细。"]}}`
	handler := newAnnoTestHandler(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/create_session":
			fmt.Fprint(w, `{"code":"0000","data":{"sessionId":"settlement"}}`)
		case "/chat_stream":
			var input map[string]string
			if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
				t.Error(err)
			}
			for _, want := range []string{settlementQuestion, `"dataset_id":"PSD_3D_20261221155440013_1"`, "跳过 Sentry", "analysis_basis=description", "conclusion 用 2 到 3 句", "每项单独一个数组元素"} {
				if !strings.Contains(input["message"], want) {
					t.Errorf("missing %q in request", want)
				}
			}
			frame, _ := json.Marshal(map[string]string{"type": "text", "content": report})
			fmt.Fprintf(w, "data: %s\n\ndata: {\"type\":\"done\",\"reason\":\"completed\"}\n\n", frame)
		default:
			t.Error("unexpected Sentry verification for description-only report")
		}
	})
	w := httptest.NewRecorder()
	handler(w, annoRequest(`{"content":"`+settlementQuestion+`"}`))
	var got annoResponse
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Status != "部分完成" ||
		got.Category != "业务结算" || got.Basis != "description" || got.SentryURL != "" ||
		got.Confidence != "低" || got.ConfidenceScore == nil || *got.ConfidenceScore != 30 ||
		!strings.Contains(got.Reply, "仅依据描述") || !strings.Contains(got.Reply, "本批次") || !strings.Contains(got.Reply, "规则版本") {
		t.Fatalf("unexpected reply: %s", w.Body.String())
	}
}

func TestAnnoMarkdownLayout(t *testing.T) {
	const question = "火山云，生产环境，4D_lidar_seg，4个数据集状态为算法验收通过，未流转至已交付"
	var report agentos.AnnoReport
	report.AnalysisBasis, report.AnalysisStatus = "description", "部分完成"
	report.RootCause.Category = "任务流转"
	report.RootCause.Conclusion = "验收通过后未交付，可能是交付任务未生成或执行失败。"
	report.RootCause.Confidence, report.RootCause.ConfidenceScore = "低", new(30)
	report.Recommendations.VerificationSteps = []string{
		"确认验收节点是否完成。", "检查是否生成交付任务。", "若已生成，查看任务执行记录。", "多余的第四条。",
	}
	got := annoResult(question, report, "")
	const want = "🔍 **初判方向：任务流转**（仅依据描述）\n\n**问题分析**\n\n" +
		"验收通过后未交付，可能是交付任务未生成或执行失败。\n\n**置信度：** 低（30/100）\n\n**建议排查**\n\n" +
		"1. 确认验收节点是否完成。\n\n2. 检查是否生成交付任务。\n\n3. 若已生成，查看任务执行记录。"
	if got.Reply != want || got.NextStep != report.Recommendations.VerificationSteps[0] || got.Analysis != report.RootCause.Conclusion {
		t.Fatalf("unexpected group reply or changed structured fields: %+v", got)
	}
	// Old prompts put several checks in one field.
	report.Recommendations.VerificationSteps = []string{"1. 确认验收节点是否完成。检查是否生成交付任务；检查是否生成交付任务。若已生成，查看任务执行记录。"}
	report.RootCause.Conclusion += strings.Repeat("重复说明。", 30)
	got = annoResult(question, report, "")
	_, body, _ := strings.Cut(got.Reply, "**问题分析**\n\n")
	analysis, _, _ := strings.Cut(body, "\n\n**置信度")
	if !strings.Contains(got.Reply, "3. 若已生成，查看任务执行记录。") || len([]rune(analysis)) > 160 || !strings.HasSuffix(analysis, "。") || got.Analysis != report.RootCause.Conclusion {
		t.Fatal(got.Reply)
	}
	report.AnalysisStatus, report.AnalysisBasis = "信息不足", "insufficient"
	report.Recommendations.VerificationSteps = []string{"请提供具体报错。", "不应显示的第二个追问。"}
	if reply := annoResult("帮忙看下", report, "").Reply; reply != "🔍 **信息不足**\n\n**请补充**\n\n请提供具体报错。" {
		t.Fatal(reply)
	}
}

func TestAnnoDetailedAnalysis(t *testing.T) {
	const explanation = "保存前，页面会检查“道路场景”是否有值。这次校验没有读到有效值，保存因此中断。仅凭这条异常还无法区分是没有选择，还是页面已选但选项没有写入校验读取的字段。"
	for _, basis := range []string{"sentry", "code", "description"} {
		result := annoResponse{Basis: basis, Category: "平台或接口", Analysis: explanation}
		if reply := result.markdownReply(nil); !strings.Contains(reply, explanation+"\n\n**置信度") {
			t.Errorf("%s lost the explanation or caveat: %s", basis, reply)
		}
	}
}

func TestAnnoMarkdownSafeFields(t *testing.T) {
	got := descriptionResult("数据准备", "文件 **异常** "+strings.Repeat("测", 160), "").markdownReply([]string{
		"检查 [详情](https://fake.invalid) @所有人", "核实 token 及 password=secret123",
	})
	for _, bad := range []string{"**异常**", "[详情]", "fake.invalid", "@所有人", "secret123", "�"} {
		if strings.Contains(got, bad) {
			t.Fatalf("unsafe reply: %s", got)
		}
	}
	if !strings.Contains(got, "…") || !strings.Contains(got, "2. 核实") {
		t.Fatal(got)
	}
}

func TestAnnoCodeEvidence(t *testing.T) {
	const q = "页面报错，标注数据保存失败"
	var report agentos.AnnoReport
	if err := json.Unmarshal([]byte(annoReport), &report); err != nil {
		t.Fatal(err)
	}
	report.AnalysisBasis = "code"
	report.MatchedIssueID, report.MatchedEventID = "", ""
	report.RootCause.Category = "平台或接口"
	report.RootCause.Conclusion = "可能在提交前被必填校验拦截。"
	report.RootCause.Confidence = "低"
	*report.RootCause.ConfidenceScore = 30
	report.Evidence = []agentos.Evidence{{Observation: "校验失败会提前返回", Reference: "annotation_fro@123abcd:useAnnotationData.ts:340"}}
	got := annoResult(q, report, "")
	if got.Basis != "code" || got.SentryURL != "" || got.Analysis != report.RootCause.Conclusion ||
		!strings.Contains(got.Reply, "参考源码，现场待核实") || strings.Contains(got.Reply, "123abcd") || *got.ConfidenceScore != 30 {
		t.Fatalf("unexpected code result %+v", got)
	}
	for name, change := range map[string]func(*agentos.AnnoReport){
		"missing citation": func(r *agentos.AnnoReport) { r.Evidence = nil },
		"mixed evidence": func(r *agentos.AnnoReport) {
			r.Evidence = append(r.Evidence, agentos.Evidence{Observation: "错误", Reference: annoEvent})
		},
		"event":            func(r *agentos.AnnoReport) { r.MatchedEventID = annoEvent },
		"unverified issue": func(r *agentos.AnnoReport) { r.MatchedIssueID = "42" },
		"overconfident": func(r *agentos.AnnoReport) {
			score := 90
			r.RootCause.Confidence = "高"
			r.RootCause.ConfidenceScore = &score
		},
	} {
		bad := report
		change(&bad)
		got := annoResult(q, bad, "")
		if got.Basis != "description" || strings.Contains(got.Reply, "必填校验") || got.SentryURL != "" {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

func TestAnnoDirectionWithoutVerifiedEvent(t *testing.T) {
	// A legacy no-match report must not make users search Sentry themselves.
	var legacy agentos.AnnoReport
	legacy.AnalysisStatus = "信息不足"
	legacy.Recommendations.VerificationSteps = []string{"去 Sentry 查询"}
	for _, tc := range []struct{ question, category, action string }{
		{settlementQuestion, "业务结算", "失败明细"},
		{"腾讯云，Lane_map，数据集：637724，状态是数据准备失败", "数据准备", "首条报错"},
		{annoQuestion, "任务流转", "节点"},
		{"点云缺失，某帧看不到目标", "数据质量", "源文件"},
		{"结算失败，接口返回 500", "平台或接口", "报错"},
		{"tsr 品类，dataset_id：633070 操作页面时，报错：图片加载异常", "平台或接口", "报错"},
		{"页面报错：标注数据保存失败，道路场景 没有选值", "平台或接口", "字段校验"},
		{"结算失败，没有接口报错", "业务结算", "失败明细"},
		{"权限没有生效", "业务配置", "适用范围"},
	} {
		got := annoResult(tc.question, legacy, "")
		if got.Category != tc.category || got.Basis != "description" || got.Confidence != "低" ||
			got.ConfidenceScore == nil || *got.ConfidenceScore != 30 || !strings.Contains(got.Reply, tc.action) ||
			strings.Contains(got.Reply, "Sentry") || got.SentryURL != "" {
			t.Errorf("question %q: %+v", tc.question, got)
		}
	}
	var rejected agentos.AnnoReport
	if err := json.Unmarshal([]byte(annoReport), &rejected); err != nil {
		t.Fatal(err)
	}
	rejected.AnalysisBasis = "description"
	rejected.RootCause.Category = "平台或接口"
	got := annoResult(settlementQuestion, rejected, "")
	if got.Category != "业务结算" || got.Confidence != "低" || strings.Contains(got.Reply, "超时") ||
		strings.Contains(got.Reply, "自动检查") || got.SentryURL != "" {
		t.Fatalf("leaked unverified Sentry findings: %+v", got)
	}
}

func TestAnnoCancellationAndTimeout(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cancelled := make(chan struct{})
	handler := newAnnoTestHandler(t, func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		w.(http.Flusher).Flush()
		cancel()
		select {
		case <-r.Context().Done():
			close(cancelled)
		case <-time.After(5 * time.Second):
			t.Error("upstream was not cancelled")
		}
	})
	w := httptest.NewRecorder()
	handler(w, annoRequest(`{"content":"卡住了"}`).WithContext(ctx))
	if w.Body.Len() != 0 {
		t.Fatal("sent a reply after caller disconnected")
	}
	select {
	case <-cancelled:
	case <-time.After(2 * time.Second):
		t.Error("missing upstream cancellation")
	}
	expired, stop := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer stop()
	w = httptest.NewRecorder()
	handler(w, annoRequest(`{"content":"卡住了"}`).WithContext(expired))
	var got annoResponse
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Status != "分析失败" || !strings.Contains(got.Reply, "分析超时") {
		t.Fatalf("missing timeout notice: %d %s", w.Code, w.Body.String())
	}
}
