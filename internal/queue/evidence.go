package queue

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"github.com/Torontostartupcoach/forge-agent/internal/logging"
)

const MaxArtifactBytes = 16 << 20
const MaxCheckOutput = 4096

type CheckSpec struct {
	TaskID string
	Args   []string
}

type CheckResult struct {
	TaskID      string   `json:"task_id"`
	Command     []string `json:"command"`
	CommandHash string   `json:"command_hash"`
	ExitCode    int      `json:"exit_code"`
	Output      string   `json:"output"`
	Truncated   bool     `json:"truncated"`
	ErrorClass  string   `json:"error_class,omitempty"`
}

type Evidence struct {
	JobID      string        `json:"job_id"`
	PlanHash   string        `json:"plan_hash"`
	TaskID     string        `json:"task_id"`
	Ordinal    int           `json:"ordinal"`
	Generation int64         `json:"generation"`
	Passed     bool          `json:"passed"`
	Final      bool          `json:"final"`
	Checks     []CheckResult `json:"checks"`
	CommitSHA  string        `json:"commit_sha,omitempty"`
	PackHash   string        `json:"pack_hash,omitempty"`
	DiffHash   string        `json:"diff_hash,omitempty"`
	CreatedAt  string        `json:"created_at"`
}

type EvidenceRef struct {
	TaskID       string `json:"task_id"`
	Ordinal      int    `json:"ordinal"`
	Generation   int64  `json:"generation"`
	EvidenceHash string `json:"evidence_hash"`
	CommitSHA    string `json:"commit_sha,omitempty"`
	PackHash     string `json:"pack_hash,omitempty"`
	DiffHash     string `json:"diff_hash,omitempty"`
}

type AttemptRecord struct {
	TaskID         string `json:"task_id"`
	Ordinal        int    `json:"ordinal"`
	StartedAt      string `json:"started_at"`
	EndedAt        string `json:"ended_at,omitempty"`
	Classification string `json:"classification,omitempty"`
	EvidenceHash   string `json:"evidence_hash,omitempty"`
}
type JobLogs struct {
	Attempts      []AttemptRecord `json:"attempts"`
	Evidence      []Evidence      `json:"verification_evidence"`
	ModelRequests []ModelRequest  `json:"model_requests,omitempty"`
}
type ProofPacket struct {
	JobID          string          `json:"job_id"`
	PlanHash       string          `json:"plan_hash"`
	BaseSHA        string          `json:"base_sha"`
	ResultSHA      string          `json:"result_sha"`
	State          string          `json:"state"`
	Reason         string          `json:"reason"`
	Simulation     bool            `json:"simulation"`
	Complete       bool            `json:"complete"`
	CompletedTasks int             `json:"completed_tasks"`
	TotalTasks     int             `json:"total_tasks"`
	Attempts       int             `json:"attempts"`
	Tokens         int64           `json:"tokens"`
	SpendMicros    int64           `json:"spend_micros"`
	Usage          *UsageTotals    `json:"model_usage,omitempty"`
	Model          string          `json:"model,omitempty"`
	Evidence       []EvidenceRef   `json:"evidence"`
	AttemptRecords []AttemptRecord `json:"attempt_records"`
	RemainingTasks []string        `json:"remaining_tasks"`
}

type ProofResponse struct {
	Packet       ProofPacket `json:"proof"`
	ArtifactHash string      `json:"artifact_hash,omitempty"`
}

func ExpectedChecks(plan Plan, index int) []CheckSpec {
	if index < 0 || index >= len(plan.Tasks) {
		return nil
	}
	tasks := plan.Tasks[index : index+1]
	// Re-run every approved check on the final candidate so changes from the
	// last group cannot invalidate a previously verified group unnoticed.
	if index == len(plan.Tasks)-1 {
		tasks = plan.Tasks
	}
	var checks []CheckSpec
	for _, task := range tasks {
		for _, args := range task.Verify {
			checks = append(checks, CheckSpec{TaskID: task.ID, Args: args})
		}
	}
	return checks
}

func CommandHash(args []string) string { data, _ := json.Marshal(args); return hash(data) }

func (s *Store) MarkVerifying(ctx context.Context, lease Lease) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	job, err := fenced(ctx, tx, lease, false)
	if err != nil {
		return err
	}
	if !job.Plan.RequiresVerification() || job.State != "running" || job.CurrentTask >= len(job.Plan.Tasks) {
		return fmt.Errorf("%w: invalid verification transition", ErrConflict)
	}
	at := now()
	if _, err := tx.ExecContext(ctx, "UPDATE jobs SET state='verifying',reason='running approved checks',updated_at=? WHERE id=?", at, job.ID); err != nil {
		return err
	}
	if err := event(ctx, tx, job.ID, "running", "verifying", "running approved checks", at); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) artifactPath(job, digest string) (string, error) {
	if len(job) != 64 || !commitSHA.MatchString(job) || len(digest) != 64 || !commitSHA.MatchString(digest) {
		return "", invalid("invalid artifact identity")
	}
	return filepath.Join("evidence", job, digest), nil
}

func (s *Store) putArtifact(job string, data []byte) (string, error) {
	if len(data) > MaxArtifactBytes {
		return "", invalid("artifact exceeds size limit")
	}
	digest := hash(data)
	path, err := s.artifactPath(job, digest)
	if err != nil {
		return "", err
	}
	root, err := os.OpenRoot(s.directory)
	if err != nil {
		return "", err
	}
	defer root.Close()
	for _, dir := range []string{"evidence", filepath.Join("evidence", job)} {
		err := root.Mkdir(dir, 0700)
		if err != nil && !os.IsExist(err) {
			return "", err
		}
		if err == nil {
			if err := syncDir(root, filepath.Dir(dir)); err != nil {
				return "", err
			}
		}
		info, err := root.Lstat(dir)
		if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
			return "", fmt.Errorf("unsafe evidence directory")
		}
	}
	if _, err := root.Lstat(path); err == nil {
		_, err := s.readArtifact(job, digest)
		return digest, err
	} else if !os.IsNotExist(err) {
		return "", err
	}
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", err
	}
	temporary := filepath.Join(filepath.Dir(path), ".stage-"+hex.EncodeToString(random[:]))
	f, err := root.OpenFile(temporary, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	defer root.Remove(temporary)
	if _, err := f.Write(data); err != nil {
		f.Close()
		return "", err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	if err := root.Rename(temporary, path); err != nil {
		return "", err
	}
	if err := syncDir(root, filepath.Dir(path)); err != nil {
		return "", err
	}
	return digest, nil
}

func (s *Store) readArtifact(job, digest string) ([]byte, error) {
	path, err := s.artifactPath(job, digest)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(s.directory)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	info, err := root.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > MaxArtifactBytes {
		return nil, fmt.Errorf("artifact unavailable or invalid")
	}
	f, err := root.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, MaxArtifactBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxArtifactBytes || hash(data) != digest {
		return nil, fmt.Errorf("artifact checksum mismatch")
	}
	return data, nil
}

// RecordEvidence atomically associates independently observed checks with the
// fenced attempt. A passing checkpoint must contain every approved check.
func (s *Store) RecordEvidence(ctx context.Context, lease Lease, taskID string, ordinal int, checks []CheckResult, commit string, pack, diff []byte) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	job, err := fenced(ctx, tx, lease, false)
	if err != nil {
		return err
	}
	if (job.State != "verifying" && !(job.State == "cancelling" && commit == "")) || !job.Plan.RequiresVerification() || job.CurrentTask >= len(job.Plan.Tasks) || job.Plan.Tasks[job.CurrentTask].ID != taskID {
		return fmt.Errorf("%w: stale verification", ErrConflict)
	}
	expected := ExpectedChecks(job.Plan, job.CurrentTask)
	if len(checks) == 0 || len(checks) > len(expected) {
		return invalid("invalid check evidence count")
	}
	passed := len(checks) == len(expected)
	redactor := logging.NewRedactor()
	for i := range checks {
		check := &checks[i]
		if check.TaskID != expected[i].TaskID || check.CommandHash != CommandHash(expected[i].Args) {
			return invalid("check evidence does not match approval")
		}
		if check.ExitCode != 0 || check.ErrorClass != "" {
			passed = false
		}
		if len(check.Output) > MaxCheckOutput*2 {
			return invalid("check output exceeds bound")
		}
		check.Output = redactor.Text(check.Output)
		check.Command = slices.Clone(expected[i].Args)
		for j, arg := range check.Command {
			check.Command[j] = redactor.Text(arg)
		}
	}
	if len(checks) < len(expected) && checks[len(checks)-1].ExitCode == 0 && checks[len(checks)-1].ErrorClass == "" {
		return invalid("incomplete check evidence without failure")
	}
	if passed != (commit != "") {
		return invalid("checkpoint requires all approved checks to pass")
	}
	evidence := Evidence{JobID: job.ID, PlanHash: job.PlanHash, TaskID: taskID, Ordinal: ordinal, Generation: lease.Generation, Passed: passed, Final: job.CurrentTask == len(job.Plan.Tasks)-1, Checks: checks, CommitSHA: commit, CreatedAt: now()}
	if passed && job.Plan.LiveExecution {
		var count int
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM model_requests WHERE job_id=? AND task_id=? AND ordinal=? AND state='complete'", job.ID, taskID, ordinal).Scan(&count); err != nil {
			return err
		}
		if count == 0 {
			return invalid("live checkpoint requires accounted model request")
		}
	}
	if passed {
		if !commitSHA.MatchString(commit) || !validPack(pack, len(job.BaseSHA)) || commit == job.BaseSHA || commit == job.Checkpoint {
			return invalid("invalid checkpoint commit or pack")
		}
		if evidence.PackHash, err = s.putArtifact(job.ID, pack); err != nil {
			return err
		}
		if evidence.DiffHash, err = s.putArtifact(job.ID, diff); err != nil {
			return err
		}
	}
	body, err := json.Marshal(evidence)
	if err != nil {
		return err
	}
	digest, err := s.putArtifact(job.ID, body)
	if err != nil {
		return err
	}
	if _, err := fenced(ctx, tx, lease, false); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, "UPDATE attempts SET ended_at=?,classification=?,usage_json='{}',output_ref=? WHERE job_id=? AND task_id=? AND ordinal=? AND ended_at IS NULL", now(), map[bool]string{true: "verified", false: "verification_failed"}[passed], digest, job.ID, taskID, ordinal)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return fmt.Errorf("%w: stale attempt", ErrConflict)
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO task_evidence(job_id,task_id,ordinal,generation,evidence_hash,commit_sha,pack_hash,diff_hash,created_at) VALUES(?,?,?,?,?,?,?,?,?)", job.ID, taskID, ordinal, lease.Generation, digest, commit, evidence.PackHash, evidence.DiffHash, now()); err != nil {
		return err
	}
	if passed {
		if _, err := tx.ExecContext(ctx, "UPDATE jobs SET current_task=current_task+1,checkpoint=?,state='running',reason='verified checkpoint persisted',updated_at=? WHERE id=?", commit, now(), job.ID); err != nil {
			return err
		}
		if err := event(ctx, tx, job.ID, "verifying", "running", "verified checkpoint persisted", now()); err != nil {
			return err
		}
	}
	return tx.Commit()
}

type queryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func evidenceRefs(ctx context.Context, db queryer, id string) ([]EvidenceRef, error) {
	rows, err := db.QueryContext(ctx, "SELECT task_id,ordinal,generation,evidence_hash,commit_sha,pack_hash,diff_hash FROM task_evidence WHERE job_id=? ORDER BY rowid", id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	refs := []EvidenceRef{}
	for rows.Next() {
		var ref EvidenceRef
		if err := rows.Scan(&ref.TaskID, &ref.Ordinal, &ref.Generation, &ref.EvidenceHash, &ref.CommitSHA, &ref.PackHash, &ref.DiffHash); err != nil {
			return nil, err
		}
		refs = append(refs, ref)
	}
	return refs, rows.Err()
}

func attempts(ctx context.Context, db queryer, id string) ([]AttemptRecord, error) {
	rows, err := db.QueryContext(ctx, "SELECT task_id,ordinal,started_at,coalesce(ended_at,''),coalesce(classification,''),coalesce(output_ref,'') FROM attempts WHERE job_id=? ORDER BY id", id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values := []AttemptRecord{}
	for rows.Next() {
		var record AttemptRecord
		if err := rows.Scan(&record.TaskID, &record.Ordinal, &record.StartedAt, &record.EndedAt, &record.Classification, &record.EvidenceHash); err != nil {
			return nil, err
		}
		values = append(values, record)
	}
	return values, rows.Err()
}
func (s *Store) Logs(ctx context.Context, id string) (JobLogs, error) {
	if _, err := s.Job(ctx, id); err != nil {
		return JobLogs{}, err
	}
	refs, err := evidenceRefs(ctx, s.db, id)
	if err != nil {
		return JobLogs{}, err
	}
	records, err := attempts(ctx, s.db, id)
	if err != nil {
		return JobLogs{}, err
	}
	logs := JobLogs{Attempts: records, Evidence: []Evidence{}}
	requests, err := modelRequests(ctx, s.db, id)
	if err != nil {
		return JobLogs{}, err
	}
	logs.ModelRequests = requests
	for _, ref := range refs {
		data, err := s.readArtifact(id, ref.EvidenceHash)
		if err != nil {
			return JobLogs{}, err
		}
		var evidence Evidence
		if err := json.Unmarshal(data, &evidence); err != nil {
			return JobLogs{}, err
		}
		logs.Evidence = append(logs.Evidence, evidence)
	}
	return logs, nil
}

func (s *Store) CheckpointPack(ctx context.Context, job Job) ([]byte, error) {
	if job.Checkpoint == "" {
		if job.CurrentTask != 0 {
			return nil, fmt.Errorf("verified cursor missing checkpoint")
		}
		return nil, nil
	}
	refs, err := evidenceRefs(ctx, s.db, job.ID)
	if err != nil {
		return nil, err
	}
	var checkpoints []EvidenceRef
	for _, ref := range refs {
		if ref.CommitSHA != "" {
			checkpoints = append(checkpoints, ref)
		}
	}
	if len(checkpoints) != job.CurrentTask || len(checkpoints) == 0 || checkpoints[len(checkpoints)-1].CommitSHA != job.Checkpoint {
		return nil, fmt.Errorf("checkpoint cursor mismatch")
	}
	for i, ref := range checkpoints {
		if i >= len(job.Plan.Tasks) || ref.TaskID != job.Plan.Tasks[i].ID {
			return nil, fmt.Errorf("checkpoint order mismatch")
		}
	}
	latest := checkpoints[len(checkpoints)-1]
	return s.readArtifact(job.ID, latest.PackHash)
}

func (s *Store) packet(ctx context.Context, db queryer, job Job, complete bool) (ProofPacket, error) {
	refs, err := evidenceRefs(ctx, db, job.ID)
	if err != nil {
		return ProofPacket{}, err
	}
	records, err := attempts(ctx, db, job.ID)
	if err != nil {
		return ProofPacket{}, err
	}
	packet := ProofPacket{AttemptRecords: records, JobID: job.ID, PlanHash: job.PlanHash, BaseSHA: job.BaseSHA, ResultSHA: job.Checkpoint, State: job.State, Reason: job.Reason, Simulation: job.Plan.Simulation, Complete: complete, CompletedTasks: job.CurrentTask, TotalTasks: len(job.Plan.Tasks), Attempts: job.AttemptCount, Evidence: refs, RemainingTasks: []string{}}
	if job.Plan.LiveExecution {
		usage, err := usageTotals(ctx, db, job.ID)
		if err != nil {
			return ProofPacket{}, err
		}
		packet.Usage = &usage
		packet.Model = job.Plan.Model
		packet.Tokens = usage.Tokens
		packet.SpendMicros = usage.SpendMicros
		if complete && (!usage.Known || usage.Requests == 0 || usage.Tokens > job.Plan.Budget.MaxTokens || usage.SpendMicros > job.Plan.Budget.MaxSpendMicros || usage.Requests > job.Plan.Budget.MaxRequests) {
			return ProofPacket{}, fmt.Errorf("live completion requires accounted usage within approved budget")
		}
	}
	if packet.ResultSHA == "" {
		packet.ResultSHA = job.BaseSHA
	}
	if job.CurrentTask < 0 || job.CurrentTask > len(job.Plan.Tasks) {
		return ProofPacket{}, fmt.Errorf("invalid checkpoint cursor")
	}
	for _, task := range job.Plan.Tasks[job.CurrentTask:] {
		packet.RemainingTasks = append(packet.RemainingTasks, task.ID)
	}
	verified := 0
	var last Evidence
	for _, ref := range refs {
		raw, err := s.readArtifact(job.ID, ref.EvidenceHash)
		if err != nil {
			return ProofPacket{}, err
		}
		var entry Evidence
		if err := json.Unmarshal(raw, &entry); err != nil {
			return ProofPacket{}, err
		}
		if entry.JobID != job.ID || entry.PlanHash != job.PlanHash || entry.TaskID != ref.TaskID || entry.Ordinal != ref.Ordinal || entry.Generation != ref.Generation || entry.CommitSHA != ref.CommitSHA || entry.PackHash != ref.PackHash || entry.DiffHash != ref.DiffHash {
			return ProofPacket{}, fmt.Errorf("evidence metadata mismatch")
		}
		if ref.CommitSHA != "" {
			if verified >= len(job.Plan.Tasks) || ref.TaskID != job.Plan.Tasks[verified].ID || !entry.Passed {
				return ProofPacket{}, fmt.Errorf("invalid checkpoint order")
			}
			expected := ExpectedChecks(job.Plan, verified)
			if len(entry.Checks) != len(expected) {
				return ProofPacket{}, fmt.Errorf("incomplete verified evidence")
			}
			for i, check := range entry.Checks {
				if check.ExitCode != 0 || check.ErrorClass != "" || check.TaskID != expected[i].TaskID || check.CommandHash != CommandHash(expected[i].Args) {
					return ProofPacket{}, fmt.Errorf("invalid verified check")
				}
			}
			if _, err := s.readArtifact(job.ID, ref.PackHash); err != nil {
				return ProofPacket{}, err
			}
			if _, err := s.readArtifact(job.ID, ref.DiffHash); err != nil {
				return ProofPacket{}, err
			}
			verified++
			last = entry
		}
	}
	if verified != job.CurrentTask || (verified > 0 && last.CommitSHA != job.Checkpoint) {
		return ProofPacket{}, fmt.Errorf("checkpoint evidence mismatch")
	}
	if complete && (verified != len(job.Plan.Tasks) || !last.Final) {
		return ProofPacket{}, fmt.Errorf("final verification required")
	}
	return packet, nil
}

func (s *Store) Proof(ctx context.Context, id string) (ProofResponse, error) {
	job, err := s.Job(ctx, id)
	if err != nil {
		return ProofResponse{}, err
	}
	if !job.Plan.RequiresVerification() {
		return ProofResponse{}, fmt.Errorf("%w: no verified job proof", ErrNotFound)
	}
	var digest string
	err = s.db.QueryRowContext(ctx, "SELECT artifact_hash FROM proofs WHERE job_id=?", id).Scan(&digest)
	if err == nil {
		data, err := s.readArtifact(id, digest)
		if err != nil {
			return ProofResponse{}, err
		}
		var packet ProofPacket
		if err := json.Unmarshal(data, &packet); err != nil {
			return ProofResponse{}, err
		}
		if packet.JobID != id || packet.PlanHash != job.PlanHash || packet.State != job.State || packet.Complete != (job.State == "completed") {
			return ProofResponse{}, fmt.Errorf("proof metadata mismatch")
		}
		// Verify every referenced evidence file again before returning completion.
		rebuilt, err := s.packet(ctx, s.db, job, packet.Complete)
		if err != nil {
			return ProofResponse{}, err
		}
		canonical, err := json.Marshal(rebuilt)
		if err != nil || !bytes.Equal(data, canonical) {
			return ProofResponse{}, fmt.Errorf("proof differs from durable evidence")
		}
		return ProofResponse{Packet: packet, ArtifactHash: digest}, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return ProofResponse{}, err
	}
	if job.State == "completed" {
		return ProofResponse{}, fmt.Errorf("completed verified simulation missing proof artifact")
	}
	packet, err := s.packet(ctx, s.db, job, false)
	return ProofResponse{Packet: packet}, err
}

func (s *Store) Artifact(ctx context.Context, id, digest string) ([]byte, error) {
	if _, err := s.artifactPath(id, digest); err != nil {
		return nil, err
	}
	var count int
	err := s.db.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM task_evidence WHERE job_id=? AND (evidence_hash=? OR pack_hash=? OR diff_hash=?))+
        (SELECT count(*) FROM proofs WHERE job_id=? AND artifact_hash=?)+(SELECT count(*) FROM campaign_projects WHERE job_id=? AND (package_hash=? OR receipt_hash=?))`, id, digest, digest, digest, id, digest, id, digest, digest).Scan(&count)
	if err != nil {
		return nil, err
	}
	if count == 0 {
		return nil, ErrNotFound
	}
	return s.readArtifact(id, digest)
}

// Git object-format checksum validates the pack container before storing it.
// Artifact addressing uses SHA-256 independently of the repository format.
func validPack(pack []byte, shaLength int) bool {
	trailer := shaLength / 2
	if len(pack) < 12+trailer || string(pack[:4]) != "PACK" || binary.BigEndian.Uint32(pack[4:8]) != 2 || binary.BigEndian.Uint32(pack[8:12]) == 0 {
		return false
	}
	body, checksum := pack[:len(pack)-trailer], pack[len(pack)-trailer:]
	if shaLength == 40 {
		digest := sha1.Sum(body)
		return bytes.Equal(digest[:], checksum)
	}
	if shaLength == 64 {
		digest := sha256.Sum256(body)
		return bytes.Equal(digest[:], checksum)
	}
	return false
}

func syncDir(root *os.Root, path string) error {
	dir, err := root.Open(path)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}
