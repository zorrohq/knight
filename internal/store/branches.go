package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

const branchColumns = `repository, issue_id, base_branch, agent_branch, pr_number, pr_url, status, plan_text, updated_at`

func scanBranch(scan rowScanner) (Branch, error) {
	var b Branch
	var updatedAt int64
	err := scan(&b.Repository, &b.IssueID, &b.BaseBranch, &b.AgentBranch, &b.PRNumber, &b.PRURL, &b.Status, &b.PlanText, &updatedAt)
	if err != nil {
		return Branch{}, err
	}
	b.UpdatedAt = unixToTime(updatedAt)
	return b, nil
}

// UpsertBranch writes b, keyed by (repository, issue_id, agent_branch): it
// tries UPDATE first (v1 pattern) and only INSERTs when no row matched.
func (s *Store) UpsertBranch(ctx context.Context, b Branch) error {
	now := time.Now()
	if b.UpdatedAt.IsZero() {
		b.UpdatedAt = now
	}

	res, err := s.db.ExecContext(ctx, `
		UPDATE branches SET base_branch = ?, pr_number = ?, pr_url = ?, status = ?, plan_text = ?, updated_at = ?
		WHERE repository = ? AND issue_id = ? AND agent_branch = ?`,
		b.BaseBranch, b.PRNumber, b.PRURL, b.Status, b.PlanText, b.UpdatedAt.Unix(),
		b.Repository, b.IssueID, b.AgentBranch)
	if err != nil {
		return fmt.Errorf("upserting branch %s/%s/%s: %w", b.Repository, b.IssueID, b.AgentBranch, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("upserting branch %s/%s/%s: %w", b.Repository, b.IssueID, b.AgentBranch, err)
	}
	if n > 0 {
		return nil
	}

	_, err = s.db.ExecContext(ctx, `
		INSERT INTO branches (repository, issue_id, base_branch, agent_branch, pr_number, pr_url, status, plan_text, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?)`,
		b.Repository, b.IssueID, b.BaseBranch, b.AgentBranch, b.PRNumber, b.PRURL, b.Status, b.PlanText, b.UpdatedAt.Unix())
	if err != nil {
		return fmt.Errorf("upserting branch %s/%s/%s: %w", b.Repository, b.IssueID, b.AgentBranch, err)
	}
	return nil
}

// GetBranch returns the most recently updated branch row for
// (repository, issueID), across any agent_branch.
func (s *Store) GetBranch(ctx context.Context, repository, issueID string) (Branch, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT `+branchColumns+` FROM branches
		WHERE repository = ? AND issue_id = ?
		ORDER BY updated_at DESC LIMIT 1`, repository, issueID)
	b, err := scanBranch(row.Scan)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Branch{}, ErrNotFound
		}
		return Branch{}, fmt.Errorf("getting branch for %s/%s: %w", repository, issueID, err)
	}
	return b, nil
}

// GetPendingPlan returns the most recently updated branch row for
// (repository, issueID) whose status is pending_confirmation, or
// ErrNotFound when there is none.
func (s *Store) GetPendingPlan(ctx context.Context, repository, issueID string) (Branch, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT `+branchColumns+` FROM branches
		WHERE repository = ? AND issue_id = ? AND status = 'pending_confirmation'
		ORDER BY updated_at DESC LIMIT 1`, repository, issueID)
	b, err := scanBranch(row.Scan)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Branch{}, ErrNotFound
		}
		return Branch{}, fmt.Errorf("getting pending plan for %s/%s: %w", repository, issueID, err)
	}
	return b, nil
}

// MarkBranchStatus updates the status of a specific branch row.
func (s *Store) MarkBranchStatus(ctx context.Context, repository, issueID, agentBranch, status string) error {
	res, err := s.db.ExecContext(ctx, `
		UPDATE branches SET status = ?, updated_at = ?
		WHERE repository = ? AND issue_id = ? AND agent_branch = ?`,
		status, time.Now().Unix(), repository, issueID, agentBranch)
	if err != nil {
		return fmt.Errorf("marking branch status for %s/%s/%s: %w", repository, issueID, agentBranch, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("marking branch status for %s/%s/%s: %w", repository, issueID, agentBranch, err)
	}
	if n == 0 {
		return fmt.Errorf("marking branch status for %s/%s/%s: %w", repository, issueID, agentBranch, ErrNotFound)
	}
	return nil
}
