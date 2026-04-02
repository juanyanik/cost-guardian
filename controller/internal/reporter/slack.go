// internal/reporter/slack.go
//
// SlackReporter sends two kinds of messages:
//
//  1. Real-time budget alerts: triggered immediately when a WorkloadPolicy's
//     projected cost exceeds its configured limit.
//
//  2. Weekly digests: a cron-driven summary of the entire cluster's top wasters,
//     total savings achieved this week, and the top 5 rightsizing recommendations.
//
// Messages use Slack's Block Kit for rich formatting. The webhook URL is
// expected to be injected via the SLACK_WEBHOOK_URL environment variable,
// which is sourced from a Kubernetes Secret — never hardcoded.

package reporter

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	costguardianv1alpha1 "github.com/youruser/k8s-cost-guardian/api/v1alpha1"
	"sigs.k8s.io/controller-runtime/pkg/log"
)

// BudgetAlert is the payload for a real-time over-budget notification.
type BudgetAlert struct {
	PolicyName   string
	Namespace    string
	SlackChannel string
	LimitUSD     float64
	ProjectedUSD float64
	TopOffenders []costguardianv1alpha1.WorkloadFinding
}

// SlackReporter sends formatted messages to Slack via an incoming webhook.
type SlackReporter struct {
	webhookURL     string
	defaultChannel string
	httpClient     *http.Client
}

// NewSlackReporter creates a new reporter. If webhookURL is empty, all
// Send* calls become no-ops — useful when Slack isn't configured.
func NewSlackReporter(webhookURL, defaultChannel string) *SlackReporter {
	return &SlackReporter{
		webhookURL:     webhookURL,
		defaultChannel: defaultChannel,
		httpClient: &http.Client{
			Timeout: 10 * time.Second,
		},
	}
}

// SendBudgetAlert fires an immediate alert to Slack when a policy's budget is breached.
func (r *SlackReporter) SendBudgetAlert(ctx context.Context, alert BudgetAlert) {
	if r.webhookURL == "" {
		return
	}
	log := log.FromContext(ctx)

	channel := alert.SlackChannel
	if channel == "" {
		channel = r.defaultChannel
	}

	overPercent := ((alert.ProjectedUSD - alert.LimitUSD) / alert.LimitUSD) * 100

	// Build a Block Kit message.
	message := slackMessage{
		Channel: channel,
		Blocks: []slackBlock{
			headerBlock("🚨 Cost Guardian: Budget Exceeded"),
			sectionBlock(fmt.Sprintf(
				"*Policy:* `%s/%s`\n*Limit:* $%.2f/mo   *Projected:* $%.2f/mo   *Over by:* %.1f%%",
				alert.Namespace, alert.PolicyName,
				alert.LimitUSD, alert.ProjectedUSD, overPercent,
			)),
			dividerBlock(),
			sectionBlock("*Top offenders:*"),
		},
	}

	for _, f := range alert.TopOffenders {
		message.Blocks = append(message.Blocks, sectionBlock(fmt.Sprintf(
			"• `%s` — $%.2f/mo  (wasted CPU: %s, mem: %s)",
			f.WorkloadName,
			f.ProjectedMonthlyCostUSD,
			f.WastedCPU.String(),
			f.WastedMemory.String(),
		)))
	}

	message.Blocks = append(message.Blocks,
		contextBlock(fmt.Sprintf("Cost Guardian • %s", time.Now().Format("2006-01-02 15:04 UTC"))),
	)

	if err := r.send(message); err != nil {
		log.Error(err, "failed to send Slack budget alert")
	}
}

// SendWeeklyDigest sends a summary of cluster-wide savings and recommendations.
// Intended to be called by a cron goroutine inside the operator.
func (r *SlackReporter) SendWeeklyDigest(ctx context.Context, digest WeeklyDigest) {
	if r.webhookURL == "" {
		return
	}
	log := log.FromContext(ctx)

	message := slackMessage{
		Channel: r.defaultChannel,
		Blocks: []slackBlock{
			headerBlock("📊 Cost Guardian: Weekly Digest"),
			sectionBlock(fmt.Sprintf(
				"*Cluster total waste this week:* $%.2f/mo\n"+
					"*Savings applied (enforce mode):* $%.2f/mo\n"+
					"*Workloads analyzed:* %d   *Policies active:* %d",
				digest.TotalWasteUSD,
				digest.SavingsAppliedUSD,
				digest.WorkloadsAnalyzed,
				digest.ActivePolicies,
			)),
			dividerBlock(),
			sectionBlock("*Top 5 rightsizing opportunities:*"),
		},
	}

	for i, rec := range digest.TopRecommendations {
		if i >= 5 {
			break
		}
		message.Blocks = append(message.Blocks, sectionBlock(fmt.Sprintf(
			"%d. `%s/%s`\n   CPU: %s → %s  |  Memory: %s → %s  |  *Save ~$%.2f/mo*",
			i+1,
			rec.Namespace, rec.WorkloadName,
			rec.RequestedCPU.String(), rec.RecommendedCPU.String(),
			rec.RequestedMemory.String(), rec.RecommendedMemory.String(),
			rec.ProjectedMonthlyCostUSD*0.3, // rough saving estimate at 30% waste
		)))
	}

	message.Blocks = append(message.Blocks,
		contextBlock("Cost Guardian • Weekly digest • Powered by love and Prometheus"),
	)

	if err := r.send(message); err != nil {
		log.Error(err, "failed to send Slack weekly digest")
	}
}

// WeeklyDigest is the payload for the weekly summary message.
type WeeklyDigest struct {
	TotalWasteUSD      float64
	SavingsAppliedUSD  float64
	WorkloadsAnalyzed  int
	ActivePolicies     int
	TopRecommendations []costguardianv1alpha1.WorkloadFinding
}

// ── Internal helpers ──────────────────────────────────────────────────────────

type slackMessage struct {
	Channel string       `json:"channel,omitempty"`
	Blocks  []slackBlock `json:"blocks"`
}

type slackBlock map[string]interface{}

func headerBlock(text string) slackBlock {
	return slackBlock{
		"type": "header",
		"text": map[string]string{"type": "plain_text", "text": text},
	}
}

func sectionBlock(text string) slackBlock {
	return slackBlock{
		"type": "section",
		"text": map[string]string{"type": "mrkdwn", "text": text},
	}
}

func dividerBlock() slackBlock {
	return slackBlock{"type": "divider"}
}

func contextBlock(text string) slackBlock {
	return slackBlock{
		"type": "context",
		"elements": []map[string]string{
			{"type": "mrkdwn", "text": text},
		},
	}
}

// send marshals the message and POSTs it to the webhook URL.
func (r *SlackReporter) send(msg slackMessage) error {
	body, err := json.Marshal(msg)
	if err != nil {
		return fmt.Errorf("marshaling slack message: %w", err)
	}

	resp, err := r.httpClient.Post(r.webhookURL, "application/json", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("posting to slack webhook: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("slack webhook returned HTTP %d", resp.StatusCode)
	}
	return nil
}
