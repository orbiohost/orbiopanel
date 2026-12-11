package agentclient

import (
	"context"
	"time"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
)

const cronCallTimeout = 30 * time.Second

// CronJob is one enabled job as the agent writes it into the crontab.
type CronJob struct {
	ID       string
	Schedule string // normalised (validate.CronSchedule)
	Command  string
}

// WriteCrontab replaces the account's crontab with jobs.
func (c *Client) WriteCrontab(ctx context.Context, a Account, jobs []CronJob) error {
	ctx, cancel := c.call(ctx, cronCallTimeout)
	defer cancel()
	req := &agentv1.WriteCrontabRequest{Meta: Meta(ctx), Account: a.ref()}
	for _, j := range jobs {
		req.Jobs = append(req.Jobs, &agentv1.CronJob{Id: j.ID, Schedule: j.Schedule, Command: j.Command})
	}
	_, err := c.api.WriteCrontab(ctx, req)
	return err
}

// CronRunResults returns a job's recorded runs that started at or after
// since (Unix ns), oldest first.
func (c *Client) CronRunResults(ctx context.Context, a Account, jobID string, since int64) ([]*agentv1.CronRun, error) {
	ctx, cancel := c.call(ctx, cronCallTimeout)
	defer cancel()
	res, err := c.api.CronRunResults(ctx, &agentv1.CronRunResultsRequest{
		Meta: Meta(ctx), Account: a.ref(), JobId: jobID, SinceUnixNano: since,
	})
	return res.GetRuns(), err
}
