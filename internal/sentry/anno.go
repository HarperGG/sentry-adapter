package sentry

import (
	"context"
	"errors"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

var numericIssueID = regexp.MustCompile(`^[1-9][0-9]{0,19}$`)

// AnnoCandidate is scoped to one concrete error event, never an Issue title
// or a representative event that might belong to a different dataset.
type AnnoCandidate struct {
	ErrorObservation
	IssueID    string `json:"issue_id"`
	Project    string `json:"project"`
	DatasetID  string `json:"dataset_id"`
	TaskType   string `json:"task_type,omitempty"`
	Cloud      string `json:"cloud,omitempty"`
	Platform   string `json:"platform,omitempty"`
	OccurredAt string `json:"occurred_at,omitempty"`
}

func (c AnnoCandidate) Matches(issueID, eventID string) bool {
	return c.IssueID == issueID && c.EventID == normalizeEventID(eventID)
}

var searchValue = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

// FindAnnoErrors bounds both the search window and the number of subsequent
// event reads. Partial results remain usable if one Issue lookup fails.
func (c *Client) FindAnnoErrors(ctx context.Context, org string, projects []string, datasetID string) ([]AnnoCandidate, error) {
	if len(projects) == 0 || !searchValue.MatchString(datasetID) {
		return nil, nil
	}
	for _, project := range projects {
		if !searchValue.MatchString(project) {
			return nil, errors.New("invalid Sentry search project")
		}
	}
	base := "/api/0/organizations/" + url.PathEscape(org) + "/issues/"
	filter := "dataset_id:" + datasetID
	query := url.Values{"statsPeriod": {"24h"}, "per_page": {"5"}, "query": {"project:[" + strings.Join(projects, ",") + "] " + filter}}
	var issues []issueResponse
	if err := c.getJSON(ctx, base+"?"+query.Encode(), &issues); err != nil {
		return nil, err
	}
	query.Set("query", filter)
	query.Set("per_page", "2")
	query.Set("full", "true")
	var candidates []AnnoCandidate
	var lookupErr error
	for _, issue := range issues[:min(len(issues), 5)] {
		if !numericIssueID.MatchString(issue.ID) || !slices.Contains(projects, issue.Project.Slug) || issue.IssueCategory == "feedback" {
			continue
		}
		var events []struct {
			errorEvent
			DateCreated string `json:"dateCreated"`
		}
		if err := c.getJSON(ctx, base+issue.ID+"/events/?"+query.Encode(), &events); err != nil {
			lookupErr = err
			continue
		}
		for _, event := range events {
			id := event.EventID
			if id == "" {
				id = event.ID
			}
			id = normalizeEventID(id)
			if id == "" || id == "00000000000000000000000000000000" || event.Type != "error" {
				continue
			}
			meta := event.metadata(id)
			if meta.DatasetID != datasetID {
				continue
			}
			observation := event.observation(id)
			if observation == nil {
				continue
			}
			candidate := AnnoCandidate{ErrorObservation: *observation, IssueID: issue.ID, Project: issue.Project.Slug, DatasetID: datasetID}
			if len(meta.TaskType) <= 96 && searchValue.MatchString(meta.TaskType) && !privateMessage.MatchString(meta.TaskType) {
				candidate.TaskType = meta.TaskType
			}
			if meta.CloudServer == "TC" || meta.CloudServer == "HS" {
				candidate.Cloud = meta.CloudServer
			}
			if diagnosticName.MatchString(event.Platform) {
				candidate.Platform = event.Platform
			}
			if when, err := time.Parse(time.RFC3339, event.DateCreated); err == nil {
				candidate.OccurredAt = when.Format(time.RFC3339)
			}
			candidates = append(candidates, candidate)
			break
		}
	}
	return candidates, lookupErr
}

// VerifyAnnoMatch returns an empty link when the Agent's evidence cannot be
// tied to the requested scope. Never follow or forward a model-provided URL.
func (c *Client) VerifyAnnoMatch(ctx context.Context, org string, projects []string, issueID, eventID, datasetID string) (string, error) {
	eventID = normalizeEventID(eventID)
	if len(projects) == 0 || !numericIssueID.MatchString(issueID) || eventID == "" || eventID == "00000000000000000000000000000000" {
		return "", nil
	}
	issue, err := c.getIssue(ctx, org, issueID)
	if err != nil {
		return "", err
	}
	if issue.ID != issueID || !slices.Contains(projects, issue.Project.Slug) {
		return "", nil
	}
	event, err := c.getIssueEvent(ctx, org, issueID, eventID)
	if err != nil {
		return "", err
	}
	if normalizeEventID(event.EventID) != eventID || (datasetID != "" && event.metadata(eventID).DatasetID != datasetID) {
		return "", nil
	}
	if strings.EqualFold(issue.IssueCategory, "feedback") {
		return c.feedbackURL(org, issueID, issue.Project.Slug, issue.Project.ID, ""), nil
	}
	return c.feedbackURL(org, issueID, "", "", ""), nil
}
