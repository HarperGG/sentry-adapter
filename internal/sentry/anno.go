package sentry

import (
	"context"
	"regexp"
	"slices"
	"strings"
)

var numericIssueID = regexp.MustCompile(`^[1-9][0-9]{0,19}$`)

// VerifyAnnoMatch returns an empty link when the Agent's evidence cannot be
// tied to the requested scope. Never follow or forward a model-provided URL.
func (c *Client) VerifyAnnoMatch(ctx context.Context, org string, projects []string, issueID, eventID, datasetID string) (string, error) {
	eventID = normalizeEventID(eventID)
	if !numericIssueID.MatchString(issueID) || eventID == "" || eventID == "00000000000000000000000000000000" {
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
