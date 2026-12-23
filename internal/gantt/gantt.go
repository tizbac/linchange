// Package gantt stores Gantt chart documents with organization sharing and
// revision-based optimistic concurrency.
package gantt

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"github.com/jmoiron/sqlx"

	"github.com/linchange/linchange/internal/store"
)

var (
	ErrInvalid      = errors.New("gantt: invalid request")
	ErrDenied       = errors.New("gantt: denied")
	ErrNotFound     = errors.New("gantt: not found")
	ErrConflict     = errors.New("gantt: a chart with that name already exists")
	ErrPrecondition = errors.New("gantt: the chart changed since it was read")
)

const (
	MaxChartsPerOwner = 100
	MaxSharesPerChart = 200
	MaxDataBytes      = 4 << 20
	MaxNameChars      = 200
)

var emailRE = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)

type Chart struct {
	ID          int64           `json:"id" db:"id"`
	Owner       string          `json:"owner" db:"owner"`
	Name        string          `json:"name" db:"name"`
	Data        json.RawMessage `json:"data,omitempty" db:"data"`
	Revision    int64           `json:"revision" db:"revision"`
	CreatedAt   time.Time       `json:"createdAt" db:"created_at"`
	UpdatedAt   time.Time       `json:"updatedAt" db:"updated_at"`
	AccessLevel string          `json:"accessLevel" db:"-"`
	CanWrite    bool            `json:"canWrite" db:"-"`
	Shares      []Share         `json:"shares,omitempty" db:"-"`
}

type Share struct {
	ID          int64  `json:"id" db:"id"`
	SubjectKind string `json:"subjectKind" db:"subject_kind"`
	Address     string `json:"address,omitempty" db:"address"`
	GroupID     int64  `json:"groupId,omitempty" db:"group_id"`
	GroupName   string `json:"groupName,omitempty" db:"group_name"`
	Level       string `json:"level" db:"level"`
}

type Service struct {
	db  *sqlx.DB
	log *slog.Logger
}

func New(db *sqlx.DB, log *slog.Logger) *Service {
	if log == nil {
		log = slog.Default()
	}
	return &Service{db: db, log: log}
}

const chartColumns = `id, owner::text, name, data, revision, created_at, updated_at`

func (s *Service) load(ctx context.Context, q store.Querier, id int64) (Chart, error) {
	var c Chart
	err := q.GetContext(ctx, &c, `SELECT `+chartColumns+` FROM gantt_charts WHERE id = $1`, id)
	if store.IsNotFound(err) {
		return Chart{}, ErrNotFound
	}
	if err != nil {
		return Chart{}, fmt.Errorf("gantt: loading chart: %w", err)
	}
	return c, nil
}

func normaliseName(name string) (string, error) {
	name = strings.Join(strings.Fields(name), " ")
	if name == "" {
		return "", fmt.Errorf("%w: a chart needs a name", ErrInvalid)
	}
	if len([]rune(name)) > MaxNameChars {
		return "", fmt.Errorf("%w: the chart name is too long", ErrInvalid)
	}
	return name, nil
}

func normaliseData(data json.RawMessage) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return json.RawMessage(`{}`), nil
	}
	if len(trimmed) > MaxDataBytes {
		return nil, fmt.Errorf("%w: the chart data is too large", ErrInvalid)
	}
	if !json.Valid(trimmed) {
		return nil, fmt.Errorf("%w: the chart data is not valid JSON", ErrInvalid)
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &obj); err != nil || obj == nil {
		return nil, fmt.Errorf("%w: the chart data must be a JSON object", ErrInvalid)
	}
	return trimmed, nil
}

func (s *Service) accessLevel(ctx context.Context, c Chart, requester string) (string, error) {
	requester = strings.ToLower(strings.TrimSpace(requester))
	if requester == "" {
		return "", nil
	}
	if strings.EqualFold(c.Owner, requester) {
		return "owner", nil
	}
	var userLevel string
	if err := s.db.GetContext(ctx, &userLevel, `
		SELECT COALESCE((SELECT level FROM gantt_chart_shares
			WHERE chart_id = $1 AND subject_kind = 'user' AND subject_address = $2), '')`,
		c.ID, requester); err != nil {
		return "", err
	}
	best := userLevel
	groups, err := store.NewGroups().ForMember(ctx, s.db, requester)
	if err != nil {
		return "", err
	}
	groupIDs := make([]int64, 0, len(groups))
	for _, g := range groups {
		groupIDs = append(groupIDs, g.ID)
	}
	if len(groupIDs) > 0 {
		var groupLevel string
		if err := s.db.GetContext(ctx, &groupLevel, `
			SELECT COALESCE(max(CASE level WHEN 'write' THEN 2 WHEN 'read' THEN 1 ELSE 0 END), 0)::text
			FROM gantt_chart_shares
			WHERE chart_id = $1 AND subject_kind = 'group' AND subject_group_id = ANY($2)`,
			c.ID, groupIDs); err != nil {
			return "", err
		}
		if groupLevel == "2" {
			best = "write"
		} else if groupLevel == "1" && best == "" {
			best = "read"
		}
	}
	return best, nil
}

func (s *Service) shares(ctx context.Context, q store.Querier, chartID int64) ([]Share, error) {
	rows, err := q.QueryxContext(ctx, `
		SELECT sh.id, sh.subject_kind, COALESCE(sh.subject_address::text, '') AS address,
		       COALESCE(sh.subject_group_id, 0) AS group_id,
		       COALESCE(g.name, '') AS group_name, sh.level
		FROM gantt_chart_shares sh
		LEFT JOIN workgroup_groups g ON g.id = sh.subject_group_id
		WHERE sh.chart_id = $1 ORDER BY sh.id`, chartID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Share, 0)
	for rows.Next() {
		var sh Share
		if err := rows.Scan(&sh.ID, &sh.SubjectKind, &sh.Address, &sh.GroupID, &sh.GroupName, &sh.Level); err != nil {
			return nil, err
		}
		out = append(out, sh)
	}
	return out, rows.Err()
}

func (s *Service) view(ctx context.Context, c Chart, requester string, withData bool) (Chart, error) {
	level, err := s.accessLevel(ctx, c, requester)
	if err != nil {
		return Chart{}, err
	}
	c.AccessLevel = level
	c.CanWrite = level == "owner" || level == "write"
	if level == "owner" {
		shares, err := s.shares(ctx, s.db, c.ID)
		if err != nil {
			return Chart{}, err
		}
		c.Shares = shares
	}
	if !withData {
		c.Data = nil
	}
	return c, nil
}

func (s *Service) ListFor(ctx context.Context, requester string) ([]Chart, []Chart, error) {
	requester = strings.ToLower(strings.TrimSpace(requester))
	own := make([]Chart, 0)
	if err := s.db.SelectContext(ctx, &own, `
		SELECT `+chartColumns+` FROM gantt_charts
		WHERE owner = $1 ORDER BY updated_at DESC`, requester); err != nil {
		return nil, nil, fmt.Errorf("gantt: listing own charts: %w", err)
	}
	for i := range own {
		v, err := s.view(ctx, own[i], requester, false)
		if err != nil {
			return nil, nil, err
		}
		own[i] = v
	}
	groups, err := store.NewGroups().ForMember(ctx, s.db, requester)
	if err != nil {
		return nil, nil, err
	}
	groupIDs := make([]int64, 0, len(groups))
	for _, g := range groups {
		groupIDs = append(groupIDs, g.ID)
	}
	shared := make([]Chart, 0)
	if len(groupIDs) > 0 {
		if err := s.db.SelectContext(ctx, &shared, `
			SELECT DISTINCT c.id, c.owner::text, c.name, c.data, c.revision, c.created_at, c.updated_at
			FROM gantt_charts c JOIN gantt_chart_shares sh ON sh.chart_id = c.id
			WHERE (sh.subject_kind = 'user' AND sh.subject_address = $1)
			   OR (sh.subject_kind = 'group' AND sh.subject_group_id = ANY($2))
			ORDER BY c.updated_at DESC`, requester, groupIDs); err != nil {
			return nil, nil, fmt.Errorf("gantt: listing shared charts: %w", err)
		}
	} else {
		if err := s.db.SelectContext(ctx, &shared, `
			SELECT DISTINCT c.id, c.owner::text, c.name, c.data, c.revision, c.created_at, c.updated_at
			FROM gantt_charts c JOIN gantt_chart_shares sh ON sh.chart_id = c.id
			WHERE sh.subject_kind = 'user' AND sh.subject_address = $1
			ORDER BY c.updated_at DESC`, requester); err != nil {
			return nil, nil, fmt.Errorf("gantt: listing shared charts: %w", err)
		}
	}
	for i := range shared {
		v, err := s.view(ctx, shared[i], requester, false)
		if err != nil {
			return nil, nil, err
		}
		shared[i] = v
	}
	return own, shared, nil
}

func (s *Service) GetFor(ctx context.Context, id int64, requester string) (Chart, error) {
	c, err := s.load(ctx, s.db, id)
	if err != nil {
		return Chart{}, err
	}
	level, err := s.accessLevel(ctx, c, requester)
	if err != nil {
		return Chart{}, err
	}
	if level == "" {
		return Chart{}, ErrNotFound
	}
	return s.view(ctx, c, requester, true)
}

func (s *Service) Create(ctx context.Context, owner, name string, data json.RawMessage) (Chart, error) {
	owner = strings.ToLower(strings.TrimSpace(owner))
	name, err := normaliseName(name)
	if err != nil {
		return Chart{}, err
	}
	data, err = normaliseData(data)
	if err != nil {
		return Chart{}, err
	}
	var id int64
	err = store.InTx(ctx, s.db, func(tx *sqlx.Tx) error {
		if _, err := tx.ExecContext(ctx,
			`SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "gantt:"+owner); err != nil {
			return err
		}
		var n int
		if err := tx.GetContext(ctx, &n, `SELECT count(*) FROM gantt_charts WHERE owner = $1`, owner); err != nil {
			return err
		}
		if n >= MaxChartsPerOwner {
			return fmt.Errorf("%w: you already have %d charts (the limit is %d)", ErrInvalid, n, MaxChartsPerOwner)
		}
		err := tx.QueryRowxContext(ctx, `
			INSERT INTO gantt_charts (owner, name, data) VALUES ($1, $2, $3)
			RETURNING id`, owner, name, []byte(data)).Scan(&id)
		if store.IsConflict(err) {
			return ErrConflict
		}
		if err != nil {
			return fmt.Errorf("gantt: creating chart: %w", err)
		}
		return nil
	})
	if err != nil {
		return Chart{}, err
	}
	return s.GetFor(ctx, id, owner)
}

func (s *Service) Update(ctx context.Context, requester string, id int64, name string, data json.RawMessage, expected *int64) (Chart, error) {
	requester = strings.ToLower(strings.TrimSpace(requester))
	c, err := s.load(ctx, s.db, id)
	if err != nil {
		return Chart{}, err
	}
	level, err := s.accessLevel(ctx, c, requester)
	if err != nil {
		return Chart{}, err
	}
	if level != "owner" && level != "write" {
		return Chart{}, ErrDenied
	}
	if name != "" {
		name, err = normaliseName(name)
		if err != nil {
			return Chart{}, err
		}
	} else {
		name = c.Name
	}
	data, err = normaliseData(data)
	if err != nil {
		return Chart{}, err
	}
	err = store.InTx(ctx, s.db, func(tx *sqlx.Tx) error {
		cur, err := s.load(ctx, tx, id)
		if err != nil {
			return err
		}
		if expected != nil && cur.Revision != *expected {
			return ErrPrecondition
		}
		_, err = tx.ExecContext(ctx, `
			UPDATE gantt_charts
			SET name = $2, data = $3, revision = revision + 1, updated_at = now()
			WHERE id = $1`, id, name, []byte(data))
		if store.IsConflict(err) {
			return ErrConflict
		}
		if err != nil {
			return fmt.Errorf("gantt: saving chart: %w", err)
		}
		return nil
	})
	if err != nil {
		return Chart{}, err
	}
	return s.GetFor(ctx, id, requester)
}

func (s *Service) Delete(ctx context.Context, requester string, id int64) error {
	c, err := s.load(ctx, s.db, id)
	if err != nil {
		return err
	}
	if !strings.EqualFold(c.Owner, strings.TrimSpace(requester)) {
		return ErrDenied
	}
	_, err = s.db.ExecContext(ctx, `DELETE FROM gantt_charts WHERE id = $1`, id)
	return err
}

func (s *Service) orgFor(ctx context.Context, address string) (store.Workgroup, error) {
	m, err := store.NewWorkgroups().MembershipForAddress(ctx, s.db, strings.ToLower(strings.TrimSpace(address)))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return store.Workgroup{}, fmt.Errorf("%w: sharing is only available inside an organization", ErrInvalid)
		}
		return store.Workgroup{}, err
	}
	return m.Workgroup, nil
}

func (s *Service) AddShare(ctx context.Context, owner string, chartID int64, subjectKind, address string, groupID int64, level string) (Chart, error) {
	c, err := s.load(ctx, s.db, chartID)
	if err != nil {
		return Chart{}, err
	}
	if !strings.EqualFold(c.Owner, strings.TrimSpace(owner)) {
		return Chart{}, ErrDenied
	}
	level = strings.ToLower(strings.TrimSpace(level))
	if level != store.DriveShareRead && level != store.DriveShareWrite {
		return Chart{}, fmt.Errorf("%w: a share level is read or write", ErrInvalid)
	}
	var count int
	if err := s.db.GetContext(ctx, &count, `SELECT count(*) FROM gantt_chart_shares WHERE chart_id = $1`, chartID); err != nil {
		return Chart{}, err
	}
	if count >= MaxSharesPerChart {
		return Chart{}, fmt.Errorf("%w: a chart can be shared with at most %d subjects", ErrInvalid, MaxSharesPerChart)
	}
	wg, err := s.orgFor(ctx, owner)
	if err != nil {
		return Chart{}, err
	}
	switch strings.ToLower(strings.TrimSpace(subjectKind)) {
	case "user":
		addr := strings.ToLower(strings.TrimSpace(address))
		if !emailRE.MatchString(addr) {
			return Chart{}, fmt.Errorf("%w: %q is not an email address", ErrInvalid, address)
		}
		if _, err := store.LoadPrincipal(ctx, s.db, addr); err != nil {
			return Chart{}, fmt.Errorf("%w: %s is not a local user", ErrInvalid, addr)
		}
		twg, err := s.orgFor(ctx, addr)
		if err != nil || twg.ID != wg.ID {
			return Chart{}, fmt.Errorf("%w: %s is not in the chart owner's organization", ErrInvalid, addr)
		}
		if _, err := s.db.ExecContext(ctx, `
			INSERT INTO gantt_chart_shares (chart_id, subject_kind, subject_address, level)
			VALUES ($1, 'user', $2, $3)
			ON CONFLICT (chart_id, subject_address) WHERE subject_kind = 'user'
			DO UPDATE SET level = EXCLUDED.level`, chartID, addr, level); err != nil {
			return Chart{}, fmt.Errorf("gantt: sharing chart: %w", err)
		}
	case "group":
		if groupID <= 0 {
			return Chart{}, fmt.Errorf("%w: choose a group", ErrInvalid)
		}
		group, err := store.NewGroups().Get(ctx, s.db, groupID)
		if err != nil {
			return Chart{}, fmt.Errorf("%w: no such group", ErrInvalid)
		}
		if group.WorkgroupID != wg.ID {
			return Chart{}, fmt.Errorf("%w: that group is not in the chart owner's organization", ErrInvalid)
		}
		if _, err := s.db.ExecContext(ctx, `
			INSERT INTO gantt_chart_shares (chart_id, subject_kind, subject_group_id, level)
			VALUES ($1, 'group', $2, $3)
			ON CONFLICT (chart_id, subject_group_id) WHERE subject_kind = 'group'
			DO UPDATE SET level = EXCLUDED.level`, chartID, groupID, level); err != nil {
			return Chart{}, fmt.Errorf("gantt: sharing chart: %w", err)
		}
	default:
		return Chart{}, fmt.Errorf("%w: the share subject must be user or group", ErrInvalid)
	}
	return s.GetFor(ctx, chartID, owner)
}

func (s *Service) RemoveShare(ctx context.Context, owner string, chartID, shareID int64) (Chart, error) {
	c, err := s.load(ctx, s.db, chartID)
	if err != nil {
		return Chart{}, err
	}
	if !strings.EqualFold(c.Owner, strings.TrimSpace(owner)) {
		return Chart{}, ErrDenied
	}
	res, err := s.db.ExecContext(ctx,
		`DELETE FROM gantt_chart_shares WHERE id = $1 AND chart_id = $2`, shareID, chartID)
	if err != nil {
		return Chart{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Chart{}, ErrNotFound
	}
	return s.GetFor(ctx, chartID, owner)
}
