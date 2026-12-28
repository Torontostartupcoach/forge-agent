package queue

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

type CampaignProject struct {
	ID    string   `json:"id"`
	After []string `json:"after,omitempty"`
	Plan  Plan     `json:"plan"`
}
type CampaignManifest struct {
	Name              string            `json:"name"`
	Approved          bool              `json:"approved"`
	TargetSeconds     int64             `json:"target_seconds"`
	RequireDeployment bool              `json:"require_deployment,omitempty"`
	Projects          []CampaignProject `json:"projects"`
}
type CampaignEntry struct {
	ID          string            `json:"id"`
	JobID       string            `json:"job_id,omitempty"`
	State       string            `json:"state"`
	PackageHash string            `json:"package_hash,omitempty"`
	ProofHash   string            `json:"proof_hash,omitempty"`
	ReceiptHash string            `json:"receipt_hash,omitempty"`
	ResultSHA   string            `json:"result_sha,omitempty"`
	Error       string            `json:"error,omitempty"`
	Deployment  *DeploymentReport `json:"deployment,omitempty"`
	Usage       *UsageTotals      `json:"usage,omitempty"`
}
type Campaign struct {
	ActiveSeconds    int64            `json:"active_seconds"`
	PackagingSeconds int64            `json:"packaging_seconds"`
	WaitingSeconds   int64            `json:"waiting_seconds"`
	ID               string           `json:"id"`
	Manifest         CampaignManifest `json:"manifest"`
	CreatedAt        string           `json:"created_at"`
	ObservedSeconds  int64            `json:"observed_seconds"`
	UpdatedAt        string           `json:"updated_at"`
	Projects         []CampaignEntry  `json:"projects"`
	State            string           `json:"state"`
	TargetReached    bool             `json:"target_reached"`
	Accepted         int              `json:"accepted"`
	TotalTokens      int64            `json:"total_tokens"`
	TotalSpendMicros int64            `json:"total_spend_micros"`
	UsageKnown       bool             `json:"usage_known"`
}

func campaignKey(id, project string) string { return "campaign-" + hash([]byte(id+":"+project)) }

func (s *Store) CreateCampaign(ctx context.Context, m CampaignManifest) (Campaign, error) {
	if m.TargetSeconds == 0 {
		m.TargetSeconds = 86400
	}
	if m.TargetSeconds < 1 || m.TargetSeconds > 604800 {
		return Campaign{}, invalid("invalid campaign duration target")
	}
	if !m.Approved || !identifier.MatchString(m.Name) || len(m.Projects) == 0 || len(m.Projects) > 32 {
		return Campaign{}, invalid("require an approved named campaign with 1–32 projects")
	}
	seen, repos := map[string]bool{}, map[string]bool{}
	for _, p := range m.Projects {
		if !identifier.MatchString(p.ID) || seen[p.ID] || repos[p.Plan.RepositoryID] {
			return Campaign{}, invalid("campaign project IDs and independent repositories must be unique")
		}
		if !p.Plan.LiveExecution || p.Plan.Simulation || p.Plan.Budget.MaxSpendMicros != 0 || !strings.HasPrefix(p.Plan.Model, "opencode/") || !strings.HasSuffix(p.Plan.Model, "-free") {
			return Campaign{}, invalid("campaign requires approved native free live execution")
		}
		for _, d := range p.After {
			if !seen[d] {
				return Campaign{}, invalid("dependencies must precede their project")
			}
		}
		repo, err := s.Repository(ctx, p.Plan.RepositoryID)
		if err != nil {
			return Campaign{}, err
		}
		if !strings.HasPrefix(repo.Source, "/") {
			return Campaign{}, invalid("campaign packages require an approved local source")
		}
		if err = validateSubmission(SubmitRequest{IdempotencyKey: "campaign-validation", Plan: p.Plan}, repo); err != nil {
			return Campaign{}, err
		}
		if err = validateBase(ctx, repo, p.Plan.BaseSHA); err != nil {
			return Campaign{}, err
		}
		seen[p.ID] = true
		repos[p.Plan.RepositoryID] = true
	}
	body, err := json.Marshal(m)
	if err != nil {
		return Campaign{}, err
	}
	id := hash(body)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Campaign{}, err
	}
	defer tx.Rollback()
	at := now()
	if _, err = tx.ExecContext(ctx, "INSERT INTO campaigns(id,manifest_json,created_at,updated_at) VALUES(?,?,?,?) ON CONFLICT(id) DO NOTHING", id, string(body), at, at); err != nil {
		return Campaign{}, err
	}
	for i, p := range m.Projects {
		if _, err = tx.ExecContext(ctx, "INSERT INTO campaign_projects(campaign_id,project_id,position) VALUES(?,?,?) ON CONFLICT(campaign_id,project_id) DO NOTHING", id, p.ID, i); err != nil {
			return Campaign{}, err
		}
	}
	if err = tx.Commit(); err != nil {
		return Campaign{}, err
	}
	return s.Campaign(ctx, id)
}

func (s *Store) Campaign(ctx context.Context, id string) (Campaign, error) {
	c := Campaign{ID: id, State: "running", UsageKnown: true}
	var body string
	err := s.db.QueryRowContext(ctx, "SELECT manifest_json,created_at,observed_seconds,updated_at,active_seconds,packaging_seconds,waiting_seconds FROM campaigns WHERE id=?", id).Scan(&body, &c.CreatedAt, &c.ObservedSeconds, &c.UpdatedAt, &c.ActiveSeconds, &c.PackagingSeconds, &c.WaitingSeconds)
	if errors.Is(err, sql.ErrNoRows) {
		return c, ErrNotFound
	}
	if err != nil {
		return c, err
	}
	if hash([]byte(body)) != id {
		return c, fmt.Errorf("campaign manifest hash mismatch")
	}
	if err = json.Unmarshal([]byte(body), &c.Manifest); err != nil {
		return c, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT project_id,coalesce(job_id,''),package_hash,proof_hash,receipt_hash,result_sha,error,deployment_json
 FROM campaign_projects WHERE campaign_id=? ORDER BY position`, id)
	if err != nil {
		return c, err
	}
	for rows.Next() {
		var p CampaignEntry
		var deployment string
		if err = rows.Scan(&p.ID, &p.JobID, &p.PackageHash, &p.ProofHash, &p.ReceiptHash, &p.ResultSHA, &p.Error, &deployment); err != nil {
			rows.Close()
			return c, err
		}
		if deployment != "" {
			if err = json.Unmarshal([]byte(deployment), &p.Deployment); err != nil {
				rows.Close()
				return c, err
			}
		}
		c.Projects = append(c.Projects, p)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return c, err
	}
	if len(c.Projects) != len(c.Manifest.Projects) {
		return c, fmt.Errorf("campaign project ledger mismatch")
	}
	accepted, terminal := 0, 0
	states := map[string]string{}
	for i := range c.Projects {
		p := &c.Projects[i]
		spec := c.Manifest.Projects[i]
		if p.ID != spec.ID {
			return c, fmt.Errorf("campaign project identity mismatch")
		}
		p.State = "waiting"
		if p.JobID != "" {
			j, e := s.Job(ctx, p.JobID)
			if e != nil {
				return c, e
			}
			p.State = j.State
			u, e := s.Usage(ctx, p.JobID)
			if e != nil {
				return c, e
			}
			p.Usage = &u
			c.TotalTokens += u.Tokens
			c.TotalSpendMicros += u.SpendMicros
			c.UsageKnown = c.UsageKnown && u.Known
			if p.State == "blocked" && j.ErrorClass == "lease_expired" {
				p.State = "recovering"
			}
			if p.State == "completed" {
				p.State = "packaging"
			}
		}
		if p.Error != "" {
			p.State = "blocked"
		}
		if p.PackageHash != "" && p.Error == "" {
			if _, error := s.readArtifact(p.JobID, p.PackageHash); error != nil {
				return c, error
			}
			if _, error := s.readArtifact(p.JobID, p.ReceiptHash); error != nil {
				return c, error
			}
			if c.Manifest.RequireDeployment && p.Deployment == nil {
				p.State = "deployment_pending"
			} else {
				p.State = "accepted"
				accepted++
			}
		}
		if p.JobID == "" {
			for _, dep := range spec.After {
				if states[dep] == "blocked" || states[dep] == "failed" || states[dep] == "cancelled" {
					p.State = "blocked"
					p.Error = "dependency " + dep + " did not complete"
				}
			}
		}
		if p.State == "accepted" || p.State == "blocked" || p.State == "failed" || p.State == "cancelled" {
			terminal++
		}
		states[p.ID] = p.State
	}
	c.Accepted = accepted
	c.TargetReached = c.ObservedSeconds >= c.Manifest.TargetSeconds
	if accepted == len(c.Projects) {
		c.State = "completed"
	} else if terminal == len(c.Projects) {
		c.State = "blocked"
	}
	return c, nil
}
func (s *Store) Campaigns(ctx context.Context) ([]Campaign, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT id FROM campaigns ORDER BY created_at,id")
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	out := []Campaign{}
	for _, id := range ids {
		c, err := s.Campaign(ctx, id)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}

// Tick is called by the controller. The idempotency key permits safe replay
// even if the process dies between Submit and recording the admission.
func (s *Store) TickCampaigns(ctx context.Context, observed int64) error {
	cs, err := s.Campaigns(ctx)
	if err != nil {
		return err
	}
	paused, err := s.QueuePaused(ctx)
	if err != nil {
		return err
	}
	if paused {
		return nil
	}
	for _, c := range cs {
		if c.State == "completed" {
			continue
		}
		states := map[string]string{}
		for _, p := range c.Projects {
			states[p.ID] = p.State
		}
		if c.State == "running" && observed > 0 {
			active, packaging, waiting := int64(0), int64(0), observed
			for _, p := range c.Projects {
				switch p.State {
				case "preparing", "running", "verifying", "cancelling":
					active = observed
					waiting = 0
				case "packaging", "deployment_pending":
					packaging = observed
					waiting = 0
				}
			}
			if active > 0 {
				packaging = 0
			}
			if _, err = s.db.ExecContext(ctx, "UPDATE campaigns SET observed_seconds=observed_seconds+?,active_seconds=active_seconds+?,packaging_seconds=packaging_seconds+?,waiting_seconds=waiting_seconds+?,updated_at=? WHERE id=?", observed, active, packaging, waiting, now(), c.ID); err != nil {
				return err
			}
		}
		busy := false
		for _, entry := range c.Projects {
			if entry.JobID != "" && entry.State != "accepted" && entry.State != "failed" && entry.State != "blocked" && entry.State != "cancelled" {
				busy = true
			}
		}
		for i, p := range c.Projects {
			spec := c.Manifest.Projects[i]
			if p.State == "packaging" {
				proof, pkg, receipt, commit, e := s.packageCampaignProject(ctx, p.JobID)
				if e != nil {
					if ctx.Err() != nil {
						return ctx.Err()
					}
					_, err = s.db.ExecContext(ctx, "UPDATE campaign_projects SET error=? WHERE campaign_id=? AND project_id=? AND package_hash=''", "package verification failed: "+e.Error(), c.ID, p.ID)
				} else {
					_, err = s.db.ExecContext(ctx, "UPDATE campaign_projects SET package_hash=?,proof_hash=?,receipt_hash=?,result_sha=? WHERE campaign_id=? AND project_id=? AND package_hash=''", pkg, proof, receipt, commit, c.ID, p.ID)
				}
				if err != nil {
					return err
				}
				continue
			}
			if p.State != "waiting" || busy {
				continue
			}
			ready := true
			for _, dep := range spec.After {
				if states[dep] != "accepted" {
					ready = false
				}
			}
			if !ready {
				continue
			}
			job, e := s.Submit(ctx, SubmitRequest{IdempotencyKey: campaignKey(c.ID, p.ID), Priority: 0, Plan: spec.Plan})
			if e != nil {
				if errors.Is(e, ErrInvalid) || errors.Is(e, ErrConflict) || errors.Is(e, ErrNotFound) {
					_, err = s.db.ExecContext(ctx, "UPDATE campaign_projects SET error=? WHERE campaign_id=? AND project_id=?", "approved source or admission no longer valid", c.ID, p.ID)
					if err != nil {
						return err
					}
					continue
				}
				return e
			}
			if _, err = s.db.ExecContext(ctx, "UPDATE campaign_projects SET job_id=? WHERE campaign_id=? AND project_id=? AND job_id IS NULL", job.ID, c.ID, p.ID); err != nil {
				return err
			}
			busy = true
		}
	}
	return nil
}
func (s *Store) RunCampaigns(ctx context.Context, report func(error)) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	last := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			current := time.Now()
			delta := current.Sub(last)
			wall := time.Duration(current.UnixNano() - last.UnixNano())
			if wall > delta {
				delta = wall
			}
			last = current
			// Time between observations above the tolerance is not observed operation.
			seconds := int64(0)
			if delta > 0 && delta <= 3*time.Second {
				seconds = int64(delta / time.Second)
				if seconds < 1 {
					seconds = 1
				}
			}
			if err := s.TickCampaigns(ctx, seconds); err != nil && ctx.Err() == nil {
				report(err)
			}
		}
	}
}
