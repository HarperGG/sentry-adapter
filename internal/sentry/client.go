package sentry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

type Client struct {
	base            *url.URL
	token           string
	http            *http.Client
	attachmentHosts map[string]bool
}

type APIError struct{ Status int }

func (e *APIError) Error() string   { return fmt.Sprintf("Sentry API returned HTTP %d", e.Status) }
func (e *APIError) Retryable() bool { return e.Status == 404 || e.Status == 429 || e.Status >= 500 }

type Attachment struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	MimeType string `json:"mimetype"`
	Size     int64  `json:"size"`
}

type Feedback struct {
	IsFeedback        bool
	IssueID           string
	EventID           string
	AssociatedErrorID string
	AttachmentEventID string
	Project           string
	Title             string
	Message           string
	Username          string
	Kind              string
	TaskType          string
	DatasetID         string
	CloudServer       string
	IssueURL          string
	Attachments       []Attachment
}

func New(baseURL, token string, attachmentRedirectHosts ...string) (*Client, error) {
	u, err := url.Parse(baseURL)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil {
		return nil, errors.New("invalid Sentry base URL")
	}
	u.Path = strings.TrimRight(u.Path, "/")
	hosts := map[string]bool{strings.ToLower(u.Hostname()): true}
	for _, host := range attachmentRedirectHosts {
		hosts[strings.ToLower(strings.TrimSpace(host))] = true
	}
	// Metadata requests never need to leave the configured Sentry API origin.
	// Attachment downloads use a separate client with an explicit redirect policy.
	metadataHTTP := &http.Client{Timeout: 12 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	return &Client{base: u, token: token, http: metadataHTTP, attachmentHosts: hosts}, nil
}

type issueResponse struct {
	ID            string `json:"id"`
	Title         string `json:"title"`
	Permalink     string `json:"permalink"`
	IssueCategory string `json:"issueCategory"`
	Metadata      struct {
		Name string `json:"name"`
	} `json:"metadata"`
	Project struct {
		ID   string `json:"id"`
		Slug string `json:"slug"`
	} `json:"project"`
}

type eventResponse struct {
	ID       string                     `json:"id"`
	EventID  string                     `json:"eventID"`
	Contexts map[string]json.RawMessage `json:"contexts"`
	Tags     []struct {
		Key   string          `json:"key"`
		Value json.RawMessage `json:"value"`
	} `json:"tags"`
}

func (c *Client) getIssue(ctx context.Context, org, issueID string) (issueResponse, error) {
	var issue issueResponse
	err := c.getJSON(ctx, "/api/0/organizations/"+url.PathEscape(org)+"/issues/"+url.PathEscape(issueID)+"/", &issue)
	return issue, err
}

func (c *Client) getIssueEvent(ctx context.Context, org, issueID, eventID string) (eventResponse, error) {
	var event eventResponse
	err := c.getJSON(ctx, "/api/0/organizations/"+url.PathEscape(org)+"/issues/"+url.PathEscape(issueID)+"/events/"+url.PathEscape(eventID)+"/", &event)
	if event.EventID == "" {
		event.EventID = event.ID
	}
	return event, err
}

func (c *Client) GetFeedback(ctx context.Context, org, issueID, preferredEventID string) (Feedback, error) {
	issue, err := c.getIssue(ctx, org, issueID)
	if err != nil {
		return Feedback{}, err
	}
	if !strings.EqualFold(issue.IssueCategory, "feedback") {
		return Feedback{IssueID: issueID, Project: issue.Project.Slug}, nil
	}
	eventID := preferredEventID
	if eventID == "" {
		eventID = "oldest"
	}
	event, err := c.getIssueEvent(ctx, org, issueID, eventID)
	if err != nil {
		return Feedback{}, err
	}
	if event.EventID != "" {
		eventID = event.EventID
	}
	if eventID == "" || eventID == "oldest" {
		return Feedback{}, errors.New("Sentry event has no ID")
	}
	f := event.metadata(eventID)
	f.IsFeedback = true
	f.IssueID, f.Project, f.Title = issueID, issue.Project.Slug, issue.Title
	if name := strings.TrimSpace(issue.Metadata.Name); name != "" {
		f.Username = name
	}
	f.IssueURL = c.feedbackURL(org, issueID, issue.Project.Slug, issue.Project.ID, issue.Permalink)
	return f, nil
}

func (event eventResponse) metadata(eventID string) Feedback {
	var details struct {
		AssociatedEventID string `json:"associated_event_id"`
		Message           string `json:"message"`
		Name              string `json:"name"`
		FeedbackType      string `json:"feedback_type"`
		Type              string `json:"type"`
		URL               string `json:"url"`
	}
	if raw, ok := event.Contexts["feedback"]; ok {
		_ = json.Unmarshal(raw, &details)
	}
	var annotationTask struct {
		TaskType  string `json:"taskType"`
		DatasetID string `json:"datasetId"`
	}
	if raw, ok := event.Contexts["annotation_task"]; ok {
		_ = json.Unmarshal(raw, &annotationTask)
	}
	var feedbackDetails struct {
		AssociatedErrorID string `json:"associated_error_id"`
		DatasetID         string `json:"dataset_id"`
		TaskType          string `json:"task_type"`
	}
	if raw, ok := event.Contexts["feedback_details"]; ok {
		_ = json.Unmarshal(raw, &feedbackDetails)
	}
	kind := ""
	taskType := ""
	datasetID := ""
	associatedIDs := []string{details.AssociatedEventID, feedbackDetails.AssociatedErrorID}
	sourceURL := strings.TrimSpace(details.URL)
	for _, tag := range event.Tags {
		var value string
		if err := json.Unmarshal(tag.Value, &value); err != nil {
			continue
		}
		value = strings.TrimSpace(value)
		switch tag.Key {
		case "associated_event_id":
			associatedIDs = append(associatedIDs, value)
		case "feedback_type", "feedback.type":
			if kind == "" {
				kind = value
			}
		case "task_type":
			if taskType == "" {
				taskType = value
			}
		case "dataset_id":
			if datasetID == "" {
				datasetID = value
			}
		case "url":
			if sourceURL == "" {
				sourceURL = value
			}
		}
	}
	if kind == "" {
		kind = strings.TrimSpace(details.FeedbackType)
	}
	// Feedback-specific tags/context take precedence over the inherited task
	// scope. Do not infer a backend task type from route or category labels.
	if taskType == "" {
		taskType = strings.TrimSpace(feedbackDetails.TaskType)
	}
	if taskType == "" {
		taskType = strings.TrimSpace(annotationTask.TaskType)
	}
	if datasetID == "" {
		datasetID = strings.TrimSpace(feedbackDetails.DatasetID)
	}
	if datasetID == "" {
		datasetID = strings.TrimSpace(annotationTask.DatasetID)
	}
	// Context "type" normally identifies the Sentry context itself ("feedback"),
	// not the application's feedback category. Keep legacy category values only.
	if kind == "" && !strings.EqualFold(strings.TrimSpace(details.Type), "feedback") {
		kind = strings.TrimSpace(details.Type)
	}
	return Feedback{
		EventID:           eventID,
		AssociatedErrorID: associatedErrorID(eventID, associatedIDs),
		Message:           details.Message, Username: strings.TrimSpace(details.Name), Kind: kind,
		TaskType: taskType, DatasetID: datasetID, CloudServer: cloudServerFromURL(sourceURL),
	}
}

var eventIDFormat = regexp.MustCompile(`^(?:[[:xdigit:]]{32}|[[:xdigit:]]{8}-[[:xdigit:]]{4}-[[:xdigit:]]{4}-[[:xdigit:]]{4}-[[:xdigit:]]{12})$`)

func normalizeEventID(raw string) string {
	id := strings.TrimSpace(raw)
	if !eventIDFormat.MatchString(id) {
		return ""
	}
	return strings.ToLower(strings.ReplaceAll(id, "-", ""))
}

func associatedErrorID(feedbackID string, candidates []string) string {
	self := normalizeEventID(feedbackID)
	for _, candidate := range candidates {
		id := normalizeEventID(candidate)
		if id != "" && id != self && id != "00000000000000000000000000000000" {
			return id
		}
	}
	return ""
}

// Cloud routing follows the business page URL's server query parameter. Sentry's
// environment describes a deployment stage and does not identify a cloud.
func cloudServerFromURL(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	query, err := url.ParseQuery(u.RawQuery)
	if err != nil || len(query["server"]) != 1 {
		return ""
	}
	return strings.ToUpper(strings.TrimSpace(query["server"][0]))
}

func (c *Client) feedbackURL(org, issueID, projectSlug, projectID, permalink string) string {
	u := *c.base
	basePath := strings.TrimRight(c.base.Path, "/") + "/organizations/" + url.PathEscape(org)
	if projectSlug != "" && projectID != "" {
		// Match the feedback detail route used by this Sentry deployment.
		u.Path = basePath + "/issues/feedback/"
		u.RawQuery = url.Values{
			"feedbackSlug": {projectSlug + ":" + issueID},
			"project":      {projectID},
		}.Encode()
		return u.String()
	}
	if permalink != "" {
		p, err := url.Parse(permalink)
		if err == nil && p.IsAbs() && p.Scheme == c.base.Scheme && strings.EqualFold(p.Host, c.base.Host) && p.User == nil {
			return p.String()
		}
	}
	u.Path = basePath + "/issues/" + url.PathEscape(issueID) + "/"
	u.RawQuery = ""
	return u.String()
}

func (c *Client) getJSON(ctx context.Context, path string, out any) error {
	u := *c.base
	u.Path = strings.TrimRight(c.base.Path, "/") + strings.SplitN(path, "?", 2)[0]
	if i := strings.IndexByte(path, '?'); i >= 0 {
		u.RawQuery = path[i+1:]
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return &APIError{Status: resp.StatusCode}
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(out)
}

// DownloadAttachment returns bounded image bytes. Sentry may redirect a
// download to object storage; only explicitly allowed HTTPS hosts are followed.
func (c *Client) DownloadAttachment(ctx context.Context, org, project, eventID string, a Attachment) ([]byte, error) {
	path := "/api/0/projects/" + url.PathEscape(org) + "/" + url.PathEscape(project) +
		"/events/" + url.PathEscape(eventID) + "/attachments/" + url.PathEscape(a.ID) + "/"
	u := *c.base
	u.Path = strings.TrimRight(c.base.Path, "/") + path
	u.RawQuery = "download=1"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	client := &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(next *http.Request, via []*http.Request) error {
		if len(via) >= 3 || next.URL.User != nil || !c.attachmentHosts[strings.ToLower(next.URL.Hostname())] ||
			(next.URL.Scheme != "https" && !(next.URL.Host == c.base.Host && c.base.Scheme == "http")) {
			return errors.New("attachment redirect host is not allowed")
		}
		if !strings.EqualFold(next.URL.Host, c.base.Host) {
			next.Header.Del("Authorization")
		}
		return nil
	}}
	resp, err := client.Do(req)
	if err != nil {
		return nil, errors.New("Sentry attachment download failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, &APIError{Status: resp.StatusCode}
	}
	if a.Size > 5<<20 || resp.ContentLength > 5<<20 {
		return nil, errors.New("screenshot exceeds 5 MiB limit")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, (5<<20)+1))
	if err != nil {
		return nil, err
	}
	if len(data) > 5<<20 {
		return nil, errors.New("screenshot exceeds 5 MiB limit")
	}
	actual := http.DetectContentType(data)
	if !(strings.HasPrefix(actual, "image/png") || strings.HasPrefix(actual, "image/jpeg") ||
		strings.HasPrefix(actual, "image/gif") || strings.HasPrefix(actual, "image/webp")) {
		return nil, errors.New("downloaded attachment is not a supported image")
	}
	return data, nil
}
