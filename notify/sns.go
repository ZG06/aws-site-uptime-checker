package notify

import (
	"ZG06/site-uptime-checker/db"
	"context"
	"fmt"
	"strings"

	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/sns"
)

func PublishDailyReport(ctx context.Context, topicARN string, report []db.DailySummary) error {
	var degraded, healthy []db.DailySummary
	var totalChecks, totalUp int

	for _, s := range report {
		totalChecks += s.TotalChecks
		totalUp += s.UpChecks

		if s.UpChecks < s.TotalChecks {
			degraded = append(degraded, s)
		} else {
			healthy = append(healthy, s)
		}
	}

	var b strings.Builder
	var failedChecks int

	// Subject line
	subject := fmt.Sprintf("Daily Uptime Report: %d/%d Healthy", len(healthy), len(report))

	// Print degraded endpoints
	fmt.Fprintf(&b, "=== DEGRADED ENDPOINTS (%d) ===\n", len(degraded))

	for _, d := range degraded {
		upTime := 0.0

		if d.TotalChecks > 0 {
			upTime = float64(d.UpChecks) / float64(d.TotalChecks) * 100
		}
		failedChecks = d.TotalChecks - d.UpChecks

		fmt.Fprintf(&b, "[WARN] %s\n", d.URL)
		fmt.Fprintf(&b, "  Uptime: %.2f%% (%d/%d passed, %d failed) | Avg Latency: %.1f ms\n",
			upTime, d.UpChecks, d.TotalChecks, failedChecks, d.AvgLatencyMs,
		)
		if d.LastError != "" {
			fmt.Fprintf(&b, "  Last Error: %s\n",
				d.LastError,
			)
		}
	}

	// Print heatlhy endpoints
	fmt.Fprintf(&b, "\n=== HEALTHY ENDPOINTS (%d) ===\n", len(healthy))

	for _, h := range healthy {
		upTime := 0.0

		if h.TotalChecks > 0 {
			upTime = float64(h.UpChecks) / float64(h.TotalChecks) * 100
		}

		fmt.Fprintf(&b, "[OK] %s — %.1f%% (%d/%d) | avg %.1f ms\n",
			h.URL, upTime, h.UpChecks, h.TotalChecks, h.AvgLatencyMs,
		)
	}

	body := b.String()

	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return fmt.Errorf("error loading config in sns.go: %s", err)
	}

	client := sns.NewFromConfig(cfg)

	_, err = client.Publish(ctx, &sns.PublishInput{
		TopicArn: &topicARN,
		Subject:  &subject,
		Message:  &body,
	})
	if err != nil {
		return fmt.Errorf("error publishing the sns topic with the daily report: %e", err)
	}

	return nil
}
