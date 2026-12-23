// Package polls implements organization polls: a poll has runs, each run has
// options, and an organization user votes once per run. Regular polls store
// the chosen options; anonymous polls store only participation and increment
// option counters, never linking a voter to a choice.
package polls

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"github.com/jmoiron/sqlx"

	"github.com/linchange/linchange/internal/notifications"
	"github.com/linchange/linchange/internal/store"
)

var (
	ErrInvalid      = errors.New("polls: invalid request")
	ErrDenied       = errors.New("polls: denied")
	ErrNotFound     = errors.New("polls: not found")
	ErrAlreadyVoted = errors.New("polls: you have already voted in this run")
	ErrLimit        = errors.New("polls: limit reached")
)

// Limits keep polls and their fan-out bounded.
const (
	MaxPollsPerOwner    = 100
	MaxRunsPerPoll      = 50
	MaxOptionsPerRun    = 50
	MaxSharesPerPoll    = 200
	MaxTitleChars       = 200
	MaxDescriptionChars = 4000
	MaxOptionChars      = 200
	MaxChoicesAllowed   = 50
)

var emailRE = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)

type Option struct {
	ID       int64  `json:"id" db:"id"`
	Label    string `json:"label" db:"label"`
	Position int    `json:"position" db:"position"`
	Votes    int64  `json:"votes" db:"votes_count"`
}

type Run struct {
	ID         int64     `json:"id" db:"id"`
	PollID     int64     `json:"pollId" db:"poll_id"`
	Title      string    `json:"title" db:"title"`
	Options    []Option  `json:"options" db:"-"`
	Voted      bool      `json:"voted"`
	MyVotes    []int64   `json:"myVotes,omitempty"`
	TotalVotes int64     `json:"totalVotes"`
	CreatedAt  time.Time `json:"createdAt" db:"created_at"`
}

type Share struct {
	ID          int64  `json:"id" db:"id"`
	SubjectKind string `json:"subjectKind" db:"subject_kind"`
	Address     string `json:"address,omitempty" db:"address"`
	GroupID     int64  `json:"groupId,omitempty" db:"group_id"`
	GroupName   string `json:"groupName,omitempty" db:"group_name"`
}

type Poll struct {
	ID            int64     `json:"id" db:"id"`
	Owner         string    `json:"owner" db:"owner"`
	WorkgroupID   int64     `json:"workgroupId" db:"workgroup_id"`
	Title         string    `json:"title" db:"title"`
	Description   string    `json:"description" db:"description"`
	Anonymous     bool      `json:"anonymous" db:"anonymous"`
	AllowMultiple bool      `json:"allowMultiple" db:"allow_multiple"`
	MaxChoices    int       `json:"maxChoices" db:"max_choices"`
	CreatedAt     time.Time `json:"createdAt" db:"created_at"`
	UpdatedAt     time.Time `json:"updatedAt" db:"updated_at"`
	AccessLevel   string    `json:"accessLevel" db:"-"`
	Shares        []Share   `json:"shares,omitempty" db:"-"`
	Runs          []Run     `json:"runs" db:"-"`
}

type RunInput struct {
	Title   string   `json:"title"`
	Options []string `json:"options"`
}

type CreateInput struct {
	Title         string
	Description   string
	Anonymous     bool
	AllowMultiple bool
	MaxChoices    int
	Runs          []RunInput
}

type UpdateInput struct {
	Title         string
	Description   string
	Anonymous     *bool
	AllowMultiple *bool
	MaxChoices    *int
}

type Options struct {
	DB            *sqlx.DB
	Notifications *notifications.Service
	Logger        *slog.Logger
}

type Service struct {
	db    *sqlx.DB
	notif *notifications.Service
	log   *slog.Logger
}

func New(opts Options) *Service {
	log := opts.Logger
	if log == nil {
		log = slog.Default()
	}
	return &Service{db: opts.DB, notif: opts.Notifications, log: log}
}

const pollColumns = `id, owner::text, workgroup_id, title, description, anonymous,
	allow_multiple, max_choices, created_at, updated_at`

func (s *Service) loadPoll(ctx context.Context, q store.Querier, id int64) (Poll, error) {
	var p Poll
	err := q.GetContext(ctx, &p, `SELECT `+pollColumns+` FROM polls WHERE id = $1`, id)
	if store.IsNotFound(err) {
		return Poll{}, ErrNotFound
	}
	if err != nil {
		return Poll{}, fmt.Errorf("polls: loading poll: %w", err)
	}
	return p, nil
}

func (s *Service) orgFor(ctx context.Context, q store.Querier, address string) (store.Workgroup, error) {
	m, err := store.NewWorkgroups().MembershipForAddress(ctx, q, strings.ToLower(strings.TrimSpace(address)))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return store.Workgroup{}, fmt.Errorf("%w: polls are only available inside an organization", ErrInvalid)
		}
		return store.Workgroup{}, err
	}
	return m.Workgroup, nil
}

func (s *Service) accessLevel(ctx context.Context, p Poll, requester string) (string, error) {
	requester = strings.ToLower(strings.TrimSpace(requester))
	if requester == "" {
		return "", nil
	}
	if strings.EqualFold(p.Owner, requester) {
		return "owner", nil
	}
	var shared bool
	if err := s.db.GetContext(ctx, &shared, `
		SELECT EXISTS (
			SELECT 1 FROM poll_shares
			WHERE poll_id = $1 AND subject_kind = 'user' AND subject_address = $2
		)`, p.ID, requester); err != nil {
		return "", err
	}
	if shared {
		return "shared", nil
	}
	groups, err := store.NewGroups().ForMember(ctx, s.db, requester)
	if err != nil {
		return "", err
	}
	for _, g := range groups {
		var ok bool
		if err := s.db.GetContext(ctx, &ok, `
			SELECT EXISTS (
				SELECT 1 FROM poll_shares
				WHERE poll_id = $1 AND subject_kind = 'group' AND subject_group_id = $2
			)`, p.ID, g.ID); err != nil {
			return "", err
		}
		if ok {
			return "shared", nil
		}
	}
	return "", nil
}

func (s *Service) shares(ctx context.Context, q store.Querier, pollID int64) ([]Share, error) {
	rows, err := q.QueryxContext(ctx, `
		SELECT sh.id, sh.subject_kind, COALESCE(sh.subject_address::text, '') AS address,
		       COALESCE(sh.subject_group_id, 0) AS group_id,
		       COALESCE(g.name, '') AS group_name
		FROM poll_shares sh
		LEFT JOIN workgroup_groups g ON g.id = sh.subject_group_id
		WHERE sh.poll_id = $1 ORDER BY sh.id`, pollID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Share, 0)
	for rows.Next() {
		var sh Share
		if err := rows.Scan(&sh.ID, &sh.SubjectKind, &sh.Address, &sh.GroupID, &sh.GroupName); err != nil {
			return nil, err
		}
		out = append(out, sh)
	}
	return out, rows.Err()
}

func (s *Service) view(ctx context.Context, p Poll, requester string) (Poll, error) {
	level, err := s.accessLevel(ctx, p, requester)
	if err != nil {
		return Poll{}, err
	}
	p.AccessLevel = level
	if level == "owner" {
		shares, err := s.shares(ctx, s.db, p.ID)
		if err != nil {
			return Poll{}, err
		}
		p.Shares = shares
	}
	var runs []Run
	if err := s.db.SelectContext(ctx, &runs, `
		SELECT id, poll_id, title, created_at FROM poll_runs
		WHERE poll_id = $1 ORDER BY id`, p.ID); err != nil {
		return Poll{}, fmt.Errorf("polls: loading runs: %w", err)
	}
	requester = strings.ToLower(strings.TrimSpace(requester))
	for i := range runs {
		opts := make([]Option, 0)
		if err := s.db.SelectContext(ctx, &opts, `
			SELECT id, label, position, votes_count FROM poll_options
			WHERE run_id = $1 ORDER BY position, id`, runs[i].ID); err != nil {
			return Poll{}, fmt.Errorf("polls: loading options: %w", err)
		}
		runs[i].Options = opts
		if err := s.db.GetContext(ctx, &runs[i].TotalVotes,
			`SELECT count(*) FROM poll_run_voters WHERE run_id = $1`, runs[i].ID); err != nil {
			return Poll{}, err
		}
		if requester != "" {
			if err := s.db.GetContext(ctx, &runs[i].Voted,
				`SELECT EXISTS (SELECT 1 FROM poll_run_voters WHERE run_id = $1 AND voter = $2)`,
				runs[i].ID, requester); err != nil {
				return Poll{}, err
			}
			if runs[i].Voted && !p.Anonymous {
				if err := s.db.SelectContext(ctx, &runs[i].MyVotes, `
					SELECT option_id FROM poll_votes WHERE run_id = $1 AND voter = $2 ORDER BY option_id`,
					runs[i].ID, requester); err != nil {
					return Poll{}, err
				}
			}
		}
	}
	if p.Anonymous {
		for i := range runs {
			runs[i].MyVotes = nil
		}
	}
	p.Runs = runs
	return p, nil
}

func (s *Service) ListFor(ctx context.Context, requester string) ([]Poll, []Poll, error) {
	requester = strings.ToLower(strings.TrimSpace(requester))
	own := make([]Poll, 0)
	if err := s.db.SelectContext(ctx, &own, `
		SELECT `+pollColumns+` FROM polls WHERE owner = $1 ORDER BY updated_at DESC`, requester); err != nil {
		return nil, nil, fmt.Errorf("polls: listing own polls: %w", err)
	}
	for i := range own {
		v, err := s.view(ctx, own[i], requester)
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
	shared := make([]Poll, 0)
	if len(groupIDs) > 0 {
		if err := s.db.SelectContext(ctx, &shared, `
			SELECT DISTINCT p.id, p.owner::text, p.workgroup_id, p.title, p.description,
			       p.anonymous, p.allow_multiple, p.max_choices, p.created_at, p.updated_at
			FROM polls p JOIN poll_shares sh ON sh.poll_id = p.id
			WHERE (sh.subject_kind = 'user' AND sh.subject_address = $1)
			   OR (sh.subject_kind = 'group' AND sh.subject_group_id = ANY($2))
			ORDER BY p.updated_at DESC`, requester, groupIDs); err != nil {
			return nil, nil, fmt.Errorf("polls: listing shared polls: %w", err)
		}
	} else {
		if err := s.db.SelectContext(ctx, &shared, `
			SELECT DISTINCT p.id, p.owner::text, p.workgroup_id, p.title, p.description,
			       p.anonymous, p.allow_multiple, p.max_choices, p.created_at, p.updated_at
			FROM polls p JOIN poll_shares sh ON sh.poll_id = p.id
			WHERE sh.subject_kind = 'user' AND sh.subject_address = $1
			ORDER BY p.updated_at DESC`, requester); err != nil {
			return nil, nil, fmt.Errorf("polls: listing shared polls: %w", err)
		}
	}
	for i := range shared {
		v, err := s.view(ctx, shared[i], requester)
		if err != nil {
			return nil, nil, err
		}
		shared[i] = v
	}
	return own, shared, nil
}

func (s *Service) GetFor(ctx context.Context, id int64, requester string) (Poll, error) {
	p, err := s.loadPoll(ctx, s.db, id)
	if err != nil {
		return Poll{}, err
	}
	level, err := s.accessLevel(ctx, p, requester)
	if err != nil {
		return Poll{}, err
	}
	if level == "" {
		return Poll{}, ErrNotFound
	}
	return s.view(ctx, p, requester)
}

func normaliseTitle(title string) (string, error) {
	title = strings.Join(strings.Fields(title), " ")
	if title == "" {
		return "", fmt.Errorf("%w: a poll needs a title", ErrInvalid)
	}
	if len([]rune(title)) > MaxTitleChars {
		return "", fmt.Errorf("%w: the title is too long", ErrInvalid)
	}
	return title, nil
}

func normaliseDescription(desc string) (string, error) {
	desc = strings.TrimSpace(desc)
	if len([]rune(desc)) > MaxDescriptionChars {
		return "", fmt.Errorf("%w: the description is too long", ErrInvalid)
	}
	return desc, nil
}

func normaliseRunInput(in RunInput) (RunInput, error) {
	in.Title = strings.Join(strings.Fields(in.Title), " ")
	if in.Title == "" {
		return RunInput{}, fmt.Errorf("%w: a run needs a title", ErrInvalid)
	}
	if len([]rune(in.Title)) > MaxTitleChars {
		return RunInput{}, fmt.Errorf("%w: the run title is too long", ErrInvalid)
	}
	if len(in.Options) < 2 {
		return RunInput{}, fmt.Errorf("%w: a run needs at least two options", ErrInvalid)
	}
	if len(in.Options) > MaxOptionsPerRun {
		return RunInput{}, fmt.Errorf("%w: a run can have at most %d options", ErrInvalid, MaxOptionsPerRun)
	}
	seen := map[string]bool{}
	opts := make([]string, 0, len(in.Options))
	for _, raw := range in.Options {
		opt := strings.Join(strings.Fields(raw), " ")
		if opt == "" {
			continue
		}
		if len([]rune(opt)) > MaxOptionChars {
			return RunInput{}, fmt.Errorf("%w: an option is too long", ErrInvalid)
		}
		key := strings.ToLower(opt)
		if seen[key] {
			continue
		}
		seen[key] = true
		opts = append(opts, opt)
	}
	if len(opts) < 2 {
		return RunInput{}, fmt.Errorf("%w: a run needs at least two distinct options", ErrInvalid)
	}
	in.Options = opts
	return in, nil
}

func validateSettings(allowMultiple bool, maxChoices int) error {
	if maxChoices < 0 || maxChoices > MaxChoicesAllowed {
		return fmt.Errorf("%w: max choices must be between 0 and %d", ErrInvalid, MaxChoicesAllowed)
	}
	if !allowMultiple && maxChoices > 1 {
		return fmt.Errorf("%w: a single-choice poll cannot have max choices above one", ErrInvalid)
	}
	return nil
}

func (s *Service) insertRun(ctx context.Context, q store.Querier, pollID int64, in RunInput) (int64, error) {
	var runID int64
	if err := q.QueryRowxContext(ctx, `
		INSERT INTO poll_runs (poll_id, title) VALUES ($1, $2) RETURNING id`,
		pollID, in.Title).Scan(&runID); err != nil {
		return 0, fmt.Errorf("polls: creating run: %w", err)
	}
	for i, label := range in.Options {
		if _, err := q.ExecContext(ctx, `
			INSERT INTO poll_options (run_id, label, position) VALUES ($1, $2, $3)`,
			runID, label, i); err != nil {
			return 0, fmt.Errorf("polls: creating option: %w", err)
		}
	}
	return runID, nil
}

func (s *Service) Create(ctx context.Context, owner string, in CreateInput) (Poll, error) {
	owner = strings.ToLower(strings.TrimSpace(owner))
	title, err := normaliseTitle(in.Title)
	if err != nil {
		return Poll{}, err
	}
	desc, err := normaliseDescription(in.Description)
	if err != nil {
		return Poll{}, err
	}
	if err := validateSettings(in.AllowMultiple, in.MaxChoices); err != nil {
		return Poll{}, err
	}
	if len(in.Runs) == 0 {
		return Poll{}, fmt.Errorf("%w: a poll needs at least one run", ErrInvalid)
	}
	if len(in.Runs) > MaxRunsPerPoll {
		return Poll{}, fmt.Errorf("%w: a poll can have at most %d runs", ErrInvalid, MaxRunsPerPoll)
	}
	runs := make([]RunInput, len(in.Runs))
	for i := range in.Runs {
		r, err := normaliseRunInput(in.Runs[i])
		if err != nil {
			return Poll{}, err
		}
		runs[i] = r
	}
	wg, err := s.orgFor(ctx, s.db, owner)
	if err != nil {
		return Poll{}, err
	}
	var pollID int64
	err = store.InTx(ctx, s.db, func(tx *sqlx.Tx) error {
		if _, err := tx.ExecContext(ctx,
			`SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "polls:"+owner); err != nil {
			return err
		}
		var n int
		if err := tx.GetContext(ctx, &n, `SELECT count(*) FROM polls WHERE owner = $1`, owner); err != nil {
			return err
		}
		if n >= MaxPollsPerOwner {
			return fmt.Errorf("%w: you already have %d polls (the limit is %d)", ErrLimit, n, MaxPollsPerOwner)
		}
		if err := tx.QueryRowxContext(ctx, `
			INSERT INTO polls (owner, workgroup_id, title, description, anonymous, allow_multiple, max_choices)
			VALUES ($1,$2,$3,$4,$5,$6,$7) RETURNING id`,
			owner, wg.ID, title, desc, in.Anonymous, in.AllowMultiple, in.MaxChoices).Scan(&pollID); err != nil {
			return fmt.Errorf("polls: creating poll: %w", err)
		}
		for _, r := range runs {
			if _, err := s.insertRun(ctx, tx, pollID, r); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return Poll{}, err
	}
	p, err := s.loadPoll(ctx, s.db, pollID)
	if err != nil {
		return Poll{}, err
	}
	return s.view(ctx, p, owner)
}

func (s *Service) Update(ctx context.Context, owner string, id int64, in UpdateInput) (Poll, error) {
	p, err := s.loadPoll(ctx, s.db, id)
	if err != nil {
		return Poll{}, err
	}
	if !strings.EqualFold(p.Owner, strings.TrimSpace(owner)) {
		return Poll{}, ErrDenied
	}
	title, err := normaliseTitle(in.Title)
	if err != nil {
		return Poll{}, err
	}
	desc, err := normaliseDescription(in.Description)
	if err != nil {
		return Poll{}, err
	}
	anonymous := p.Anonymous
	if in.Anonymous != nil {
		anonymous = *in.Anonymous
	}
	allowMultiple := p.AllowMultiple
	if in.AllowMultiple != nil {
		allowMultiple = *in.AllowMultiple
	}
	maxChoices := p.MaxChoices
	if in.MaxChoices != nil {
		maxChoices = *in.MaxChoices
	}
	if err := validateSettings(allowMultiple, maxChoices); err != nil {
		return Poll{}, err
	}
	var votes int
	if err := s.db.GetContext(ctx, &votes, `
		SELECT count(*) FROM poll_run_voters v JOIN poll_runs r ON r.id = v.run_id
		WHERE r.poll_id = $1`, id); err != nil {
		return Poll{}, err
	}
	if votes > 0 && (anonymous != p.Anonymous || allowMultiple != p.AllowMultiple || maxChoices != p.MaxChoices) {
		return Poll{}, fmt.Errorf("%w: voting settings cannot change after votes have been cast", ErrInvalid)
	}
	if _, err := s.db.ExecContext(ctx, `
		UPDATE polls SET title=$2, description=$3, anonymous=$4,
			allow_multiple=$5, max_choices=$6, updated_at=now()
		WHERE id=$1`, id, title, desc, anonymous, allowMultiple, maxChoices); err != nil {
		return Poll{}, fmt.Errorf("polls: updating poll: %w", err)
	}
	p, err = s.loadPoll(ctx, s.db, id)
	if err != nil {
		return Poll{}, err
	}
	return s.view(ctx, p, owner)
}

func (s *Service) Delete(ctx context.Context, owner string, id int64) error {
	p, err := s.loadPoll(ctx, s.db, id)
	if err != nil {
		return err
	}
	if !strings.EqualFold(p.Owner, strings.TrimSpace(owner)) {
		return ErrDenied
	}
	_, err = s.db.ExecContext(ctx, `DELETE FROM polls WHERE id = $1`, id)
	return err
}

func (s *Service) AddRun(ctx context.Context, owner string, pollID int64, in RunInput) (Poll, error) {
	p, err := s.loadPoll(ctx, s.db, pollID)
	if err != nil {
		return Poll{}, err
	}
	if !strings.EqualFold(p.Owner, strings.TrimSpace(owner)) {
		return Poll{}, ErrDenied
	}
	run, err := normaliseRunInput(in)
	if err != nil {
		return Poll{}, err
	}
	var n int
	if err := s.db.GetContext(ctx, &n, `SELECT count(*) FROM poll_runs WHERE poll_id = $1`, pollID); err != nil {
		return Poll{}, err
	}
	if n >= MaxRunsPerPoll {
		return Poll{}, fmt.Errorf("%w: a poll can have at most %d runs", ErrLimit, MaxRunsPerPoll)
	}
	if _, err := s.insertRun(ctx, s.db, pollID, run); err != nil {
		return Poll{}, err
	}
	_, _ = s.db.ExecContext(ctx, `UPDATE polls SET updated_at=now() WHERE id=$1`, pollID)
	return s.GetFor(ctx, pollID, owner)
}

func (s *Service) DeleteRun(ctx context.Context, owner string, pollID, runID int64) (Poll, error) {
	p, err := s.loadPoll(ctx, s.db, pollID)
	if err != nil {
		return Poll{}, err
	}
	if !strings.EqualFold(p.Owner, strings.TrimSpace(owner)) {
		return Poll{}, ErrDenied
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM poll_runs WHERE id = $1 AND poll_id = $2`, runID, pollID)
	if err != nil {
		return Poll{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Poll{}, ErrNotFound
	}
	return s.GetFor(ctx, pollID, owner)
}

func (s *Service) AddShare(ctx context.Context, owner string, pollID int64, subjectKind, address string, groupID int64) (Poll, error) {
	p, err := s.loadPoll(ctx, s.db, pollID)
	if err != nil {
		return Poll{}, err
	}
	if !strings.EqualFold(p.Owner, strings.TrimSpace(owner)) {
		return Poll{}, ErrDenied
	}
	var count int
	if err := s.db.GetContext(ctx, &count, `SELECT count(*) FROM poll_shares WHERE poll_id = $1`, pollID); err != nil {
		return Poll{}, err
	}
	if count >= MaxSharesPerPoll {
		return Poll{}, fmt.Errorf("%w: a poll can be shared with at most %d subjects", ErrLimit, MaxSharesPerPoll)
	}
	subjectKind = strings.ToLower(strings.TrimSpace(subjectKind))
	var recipients []string
	switch subjectKind {
	case "user":
		addr := strings.ToLower(strings.TrimSpace(address))
		if !emailRE.MatchString(addr) {
			return Poll{}, fmt.Errorf("%w: %q is not an email address", ErrInvalid, address)
		}
		if !strings.Contains(addr, "@") {
			return Poll{}, fmt.Errorf("%w: %q is not an email address", ErrInvalid, address)
		}
		if _, err := store.LoadPrincipal(ctx, s.db, addr); err != nil {
			return Poll{}, fmt.Errorf("%w: %s is not a local user", ErrInvalid, addr)
		}
		wg, err := s.orgFor(ctx, s.db, addr)
		if err != nil || wg.ID != p.WorkgroupID {
			return Poll{}, fmt.Errorf("%w: %s is not in this poll's organization", ErrInvalid, addr)
		}
		var inserted int64
		err = s.db.QueryRowxContext(ctx, `
			INSERT INTO poll_shares (poll_id, subject_kind, subject_address)
			VALUES ($1, 'user', $2)
			ON CONFLICT (poll_id, subject_address) WHERE subject_kind = 'user'
			DO NOTHING RETURNING id`, pollID, addr).Scan(&inserted)
		if err != nil && !store.IsNotFound(err) {
			return Poll{}, fmt.Errorf("polls: sharing poll: %w", err)
		}
		if err == nil {
			recipients = append(recipients, addr)
		}
	case "group":
		if groupID <= 0 {
			return Poll{}, fmt.Errorf("%w: choose a group", ErrInvalid)
		}
		group, err := store.NewGroups().Get(ctx, s.db, groupID)
		if err != nil {
			return Poll{}, fmt.Errorf("%w: no such group", ErrInvalid)
		}
		if group.WorkgroupID != p.WorkgroupID {
			return Poll{}, fmt.Errorf("%w: that group is not in this poll's organization", ErrInvalid)
		}
		var inserted int64
		err = s.db.QueryRowxContext(ctx, `
			INSERT INTO poll_shares (poll_id, subject_kind, subject_group_id)
			VALUES ($1, 'group', $2)
			ON CONFLICT (poll_id, subject_group_id) WHERE subject_kind = 'group'
			DO NOTHING RETURNING id`, pollID, groupID).Scan(&inserted)
		if err != nil && !store.IsNotFound(err) {
			return Poll{}, fmt.Errorf("polls: sharing poll: %w", err)
		}
		if err == nil {
			members, merr := store.NewGroups().Members(ctx, s.db, groupID)
			if merr == nil {
				recipients = members
			}
		}
	default:
		return Poll{}, fmt.Errorf("%w: the share subject must be user or group", ErrInvalid)
	}
	s.notifyInvites(ctx, p, recipients)
	_, _ = s.db.ExecContext(ctx, `UPDATE polls SET updated_at=now() WHERE id=$1`, pollID)
	return s.GetFor(ctx, pollID, owner)
}

func (s *Service) notifyInvites(ctx context.Context, p Poll, recipients []string) {
	if s.notif == nil || len(recipients) == 0 {
		return
	}
	seen := map[string]bool{}
	for _, raw := range recipients {
		addr := strings.ToLower(strings.TrimSpace(raw))
		if addr == "" || addr == strings.ToLower(p.Owner) || seen[addr] {
			continue
		}
		seen[addr] = true
		if _, err := store.LoadPrincipal(ctx, s.db, addr); err != nil {
			continue
		}
		title := "Poll invitation: " + p.Title
		body := "You have been invited to vote in \"" + p.Title + "\"."
		if err := s.notif.Create(ctx, addr, "poll_invite", title, body,
			fmt.Sprintf("/apps/polls/%d", p.ID)); err != nil {
			s.log.Warn("polls: notifying invitee failed", "poll", p.ID, "owner", addr, "error", err)
		}
	}
}

func (s *Service) RemoveShare(ctx context.Context, owner string, pollID, shareID int64) (Poll, error) {
	p, err := s.loadPoll(ctx, s.db, pollID)
	if err != nil {
		return Poll{}, err
	}
	if !strings.EqualFold(p.Owner, strings.TrimSpace(owner)) {
		return Poll{}, ErrDenied
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM poll_shares WHERE id = $1 AND poll_id = $2`, shareID, pollID)
	if err != nil {
		return Poll{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Poll{}, ErrNotFound
	}
	return s.GetFor(ctx, pollID, owner)
}

// Vote records one user's vote in one run. Anonymous polls never write the
// voter-to-option mapping; only the participation row and option counters.
func (s *Service) Vote(ctx context.Context, pollID, runID int64, voter string, optionIDs []int64) (Poll, error) {
	voter = strings.ToLower(strings.TrimSpace(voter))
	p, err := s.loadPoll(ctx, s.db, pollID)
	if err != nil {
		return Poll{}, err
	}
	level, err := s.accessLevel(ctx, p, voter)
	if err != nil {
		return Poll{}, err
	}
	if level == "" {
		return Poll{}, ErrNotFound
	}
	wg, err := s.orgFor(ctx, s.db, voter)
	if err != nil || wg.ID != p.WorkgroupID {
		return Poll{}, fmt.Errorf("%w: only members of this poll's organization may vote", ErrDenied)
	}
	var title string
	if err := s.db.GetContext(ctx, &title, `SELECT title FROM poll_runs WHERE id = $1 AND poll_id = $2`, runID, pollID); err != nil {
		if store.IsNotFound(err) {
			return Poll{}, ErrNotFound
		}
		return Poll{}, err
	}
	seen := map[int64]bool{}
	uniq := make([]int64, 0, len(optionIDs))
	for _, id := range optionIDs {
		if id <= 0 || seen[id] {
			continue
		}
		seen[id] = true
		uniq = append(uniq, id)
	}
	if len(uniq) == 0 {
		return Poll{}, fmt.Errorf("%w: choose at least one option", ErrInvalid)
	}
	if !p.AllowMultiple {
		if len(uniq) != 1 {
			return Poll{}, fmt.Errorf("%w: this run allows one choice only", ErrInvalid)
		}
	} else if p.MaxChoices > 0 && len(uniq) > p.MaxChoices {
		return Poll{}, fmt.Errorf("%w: choose at most %d options", ErrInvalid, p.MaxChoices)
	}
	var valid int
	if err := s.db.GetContext(ctx, &valid, `
		SELECT count(*) FROM poll_options WHERE run_id = $1 AND id = ANY($2)`, runID, uniq); err != nil {
		return Poll{}, err
	}
	if valid != len(uniq) {
		return Poll{}, fmt.Errorf("%w: an option does not belong to this run", ErrInvalid)
	}
	err = store.InTx(ctx, s.db, func(tx *sqlx.Tx) error {
		res, err := tx.ExecContext(ctx, `
			INSERT INTO poll_run_voters (run_id, voter) VALUES ($1, $2)
			ON CONFLICT (run_id, voter) DO NOTHING`, runID, voter)
		if err != nil {
			return fmt.Errorf("polls: recording voter: %w", err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrAlreadyVoted
		}
		for _, optID := range uniq {
			if _, err := tx.ExecContext(ctx, `
				UPDATE poll_options SET votes_count = votes_count + 1
				WHERE id = $1 AND run_id = $2`, optID, runID); err != nil {
				return fmt.Errorf("polls: counting vote: %w", err)
			}
			if !p.Anonymous {
				if _, err := tx.ExecContext(ctx, `
					INSERT INTO poll_votes (run_id, voter, option_id) VALUES ($1, $2, $3)`,
					runID, voter, optID); err != nil {
					return fmt.Errorf("polls: recording vote: %w", err)
				}
			}
		}
		return nil
	})
	if err != nil {
		return Poll{}, err
	}
	return s.GetFor(ctx, pollID, voter)
}
