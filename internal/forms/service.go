// Package forms implements shareable forms: a creator defines a rich-text
// description and ordered fields, shares the form with local accounts and/or
// a public link, and every submission is written to a CSV or XLSX file in the
// creator's drive. Soft-deleted fields stay as output columns so existing
// answers are never lost.
package forms

import (
	"context"
	"crypto/rand"
	"encoding/csv"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/mail"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jmoiron/sqlx"

	"github.com/linchange/linchange/internal/files"
	mailfmt "github.com/linchange/linchange/internal/mail"
	"github.com/linchange/linchange/internal/store"
)

var (
	ErrInvalid  = errors.New("forms: invalid request")
	ErrDenied   = errors.New("forms: denied")
	ErrNotFound = errors.New("forms: not found")
	ErrLimit    = errors.New("forms: limit reached")
	ErrConflict = errors.New("forms: conflict")
)

// Limits keep form creation and response growth bounded.
const (
	MaxFormsPerOwner      = 100
	MaxSubmissionsPerForm = 10000
)

// Field types. Each has its own input shape on the client and its own
// validation on the server.
const (
	TypeShortText  = "short_text"
	TypeLongText   = "long_text"
	TypeEmail      = "email"
	TypePhone      = "phone"
	TypeURL        = "url"
	TypeNumber     = "number"
	TypeDate       = "date"
	TypeTime       = "time"
	TypeDateTime   = "datetime"
	TypeCheckbox   = "checkbox"
	TypeRadio      = "radio"
	TypeCheckboxes = "checkboxes"
	TypeSelect     = "select"
	TypeRating     = "rating"
	TypeScale      = "scale"
	TypeSection    = "section"
)

var fieldTypes = map[string]bool{
	TypeShortText: true, TypeLongText: true, TypeEmail: true, TypePhone: true,
	TypeURL: true, TypeNumber: true, TypeDate: true, TypeTime: true,
	TypeDateTime: true, TypeCheckbox: true, TypeRadio: true, TypeCheckboxes: true,
	TypeSelect: true, TypeRating: true, TypeScale: true, TypeSection: true,
}

// Condition makes a field visible only when another field has a particular
// selection or checked state.
type Condition struct {
	FieldID  int64  `json:"fieldId"`
	Operator string `json:"operator"`
	Value    string `json:"value,omitempty"`
}

func conditionTargetType(t string) bool {
	return t == TypeCheckbox || t == TypeRadio || t == TypeCheckboxes || t == TypeSelect
}

func validOperator(op string) bool {
	switch op {
	case "checked", "unchecked", "equals", "not_equals", "includes", "not_includes":
		return true
	}
	return false
}

func choiceType(t string) bool {
	return t == TypeRadio || t == TypeCheckboxes || t == TypeSelect
}

// Field is one form field. ID is zero on a new field submitted by the builder;
// soft-deleted fields keep their row (and column) but are not rendered.
type Field struct {
	ID          int64          `json:"id" db:"id"`
	FormID      int64          `json:"-" db:"form_id"`
	Name        string         `json:"name" db:"name"`
	Type        string         `json:"type" db:"type"`
	Required    bool           `json:"required" db:"required"`
	Placeholder string         `json:"placeholder" db:"placeholder"`
	HelpText    string         `json:"helpText" db:"help_text"`
	Options     []string       `json:"options" db:"options"`
	Settings    map[string]any `json:"settings" db:"settings"`
	Condition   *Condition     `json:"condition,omitempty" db:"condition"`
	Position    int            `json:"position" db:"position"`
	DeletedAt   *time.Time     `json:"-" db:"deleted_at"`
}

// Share is one grant on a form: a local user or an organization group, with
// fill (view and submit), edit (also change the form) or manage (also manage
// shares and read submissions) permission.
type Share struct {
	ID          int64  `json:"id" db:"id"`
	SubjectKind string `json:"subjectKind" db:"subject_kind"`
	Address     string `json:"address,omitempty" db:"address"`
	GroupID     int64  `json:"groupId,omitempty" db:"group_id"`
	GroupName   string `json:"groupName,omitempty" db:"group_name"`
	Level       string `json:"level" db:"level"`
}

// Share levels, lowest to highest.
const (
	ShareFill   = "fill"
	ShareEdit   = "edit"
	ShareManage = "manage"
)

func shareRank(level string) int {
	switch level {
	case ShareManage:
		return 3
	case ShareEdit:
		return 2
	case ShareFill:
		return 1
	default:
		return 0
	}
}

// Form is the owner's full view of a form.
type Form struct {
	ID              int64     `json:"id" db:"id"`
	PublicToken     string    `json:"publicToken" db:"public_token"`
	Owner           string    `json:"owner" db:"owner"`
	Title           string    `json:"title" db:"title"`
	Description     string    `json:"description" db:"description"`
	TargetFolderID  int64     `json:"targetFolderId" db:"target_folder_id"`
	OutputFileID    int64     `json:"outputFileId" db:"output_file_id"`
	OutputName      string    `json:"outputName" db:"output_name"`
	Format          string    `json:"format" db:"format"`
	PublicEnabled   bool      `json:"publicEnabled" db:"public_enabled"`
	LimitOneUser    bool      `json:"limitOnePerUser" db:"limit_one_user"`
	IPLimit         int       `json:"ipLimit" db:"ip_limit"`
	CreatedAt       time.Time `json:"createdAt" db:"created_at"`
	UpdatedAt       time.Time `json:"updatedAt" db:"updated_at"`
	Fields          []Field   `json:"fields"`
	Shares          []Share   `json:"shares,omitempty"`
	SubmissionCount int64     `json:"submissionCount"`
	PublicURL       string    `json:"publicUrl,omitempty"`
	OutputFileURL   string    `json:"outputFileUrl,omitempty"`
	AccessLevel     string    `json:"accessLevel"`
	CanEdit         bool      `json:"canEdit"`
	CanManage       bool      `json:"canManage"`
}

// Submission is one complete response, as the owner sees it.
type Submission struct {
	ID          int64          `json:"id"`
	SubmittedBy string         `json:"submittedBy"`
	IP          string         `json:"ip"`
	Data        map[string]any `json:"data"`
	CreatedAt   time.Time      `json:"createdAt"`
}

// FieldInput is one field in a create/update request.
type FieldInput struct {
	ID          int64          `json:"id"`
	Name        string         `json:"name"`
	Type        string         `json:"type"`
	Required    bool           `json:"required"`
	Placeholder string         `json:"placeholder"`
	HelpText    string         `json:"helpText"`
	Options     []string       `json:"options"`
	Settings    map[string]any `json:"settings"`
	Condition   *Condition     `json:"condition,omitempty"`
}

// CreateInput is what the builder posts to create a form.
type CreateInput struct {
	Title          string
	Description    string
	TargetFolderID int64
	OutputName     string
	Format         string
	PublicEnabled  bool
	LimitOneUser   bool
	IPLimit        int
	Fields         []FieldInput
}

// UpdateInput edits a form's content and settings; the output file and folder
// are fixed at creation time. Nil settings keep their current values.
type UpdateInput struct {
	Title         string
	Description   string
	PublicEnabled *bool
	LimitOneUser  *bool
	IPLimit       *int
	Fields        []FieldInput
}

// Options configures the forms service.
type Options struct {
	DB        *sqlx.DB
	Drive     *files.Service
	PublicURL string
	Logger    *slog.Logger
}

// Service owns forms and their submissions.
type Service struct {
	db        *sqlx.DB
	drive     *files.Service
	publicURL string
	log       *slog.Logger

	mu    sync.Mutex
	locks map[int64]*sync.Mutex
}

func New(opts Options) *Service {
	log := opts.Logger
	if log == nil {
		log = slog.Default()
	}
	return &Service{
		db: opts.DB, drive: opts.Drive,
		publicURL: strings.TrimSuffix(opts.PublicURL, "/"),
		log:       log, locks: make(map[int64]*sync.Mutex),
	}
}

func (s *Service) formLock(id int64) *sync.Mutex {
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.locks[id]
	if l == nil {
		l = &sync.Mutex{}
		s.locks[id] = l
	}
	return l
}

const formColumns = `id, public_token, owner, title, description, target_folder_id,
	output_file_id, output_name, format, public_enabled, limit_one_user, ip_limit,
	created_at, updated_at`

const formColumnsF = `f.id, f.public_token, f.owner, f.title, f.description, f.target_folder_id,
	f.output_file_id, f.output_name, f.format, f.public_enabled, f.limit_one_user, f.ip_limit,
	f.created_at, f.updated_at`

const fieldColumns = `id, form_id, name, type, required, placeholder, help_text,
	options, settings, condition, position, deleted_at`

type settingsJSON []byte

// scanForm loads one form row. Fields are loaded separately.
func (s *Service) loadForm(ctx context.Context, q store.Querier, where string, arg any) (Form, error) {
	var f Form
	err := q.GetContext(ctx, &f, `SELECT `+formColumns+` FROM forms WHERE `+where, arg)
	if store.IsNotFound(err) {
		return Form{}, ErrNotFound
	}
	if err != nil {
		return Form{}, fmt.Errorf("forms: loading form: %w", err)
	}
	return f, nil
}

func (s *Service) loadFields(ctx context.Context, q store.Querier, formID int64, includeDeleted bool) ([]Field, error) {
	query := `SELECT ` + fieldColumns + ` FROM form_fields WHERE form_id = $1`
	if includeDeleted {
		// Columns are kept in creation order so old columns never move and a
		// new field is appended at the end.
		query += ` ORDER BY id ASC`
	} else {
		query += ` AND deleted_at IS NULL ORDER BY position ASC, id ASC`
	}
	rows, err := q.QueryxContext(ctx, query, formID)
	if err != nil {
		return nil, fmt.Errorf("forms: loading fields: %w", err)
	}
	defer rows.Close()
	out := make([]Field, 0)
	for rows.Next() {
		var f Field
		var opts, settings, cond []byte
		if err := rows.Scan(&f.ID, &f.FormID, &f.Name, &f.Type, &f.Required,
			&f.Placeholder, &f.HelpText, &opts, &settings, &cond, &f.Position, &f.DeletedAt); err != nil {
			return nil, fmt.Errorf("forms: scanning field: %w", err)
		}
		if len(opts) > 0 {
			_ = jsonUnmarshal(opts, &f.Options)
		}
		if len(settings) > 0 {
			_ = jsonUnmarshal(settings, &f.Settings)
		}
		if len(cond) > 0 {
			var c Condition
			if jsonUnmarshal(cond, &c) == nil && c.FieldID != 0 && validOperator(c.Operator) {
				f.Condition = &c
			}
		}
		if f.Options == nil {
			f.Options = []string{}
		}
		if f.Settings == nil {
			f.Settings = map[string]any{}
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (s *Service) loadShares(ctx context.Context, q store.Querier, formID int64) ([]Share, error) {
	rows, err := q.QueryxContext(ctx, `
		SELECT sh.id, sh.subject_kind, COALESCE(sh.subject_address::text, '') AS address,
		       COALESCE(sh.subject_group_id, 0) AS group_id,
		       COALESCE(g.name, '') AS group_name, sh.level
		FROM form_shares sh
		LEFT JOIN workgroup_groups g ON g.id = sh.subject_group_id
		WHERE sh.form_id = $1
		ORDER BY sh.id`, formID)
	if err != nil {
		return nil, fmt.Errorf("forms: loading shares: %w", err)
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

// accessLevel resolves the caller's permission on a form: owner, manage, edit,
// fill, or "" when no grant applies.
func (s *Service) accessLevel(ctx context.Context, f Form, requester string) (string, error) {
	requester = strings.ToLower(strings.TrimSpace(requester))
	if requester == "" {
		return "", nil
	}
	if strings.EqualFold(f.Owner, requester) {
		return "owner", nil
	}
	groups, err := store.NewGroups().ForMember(ctx, s.db, requester)
	if err != nil {
		return "", fmt.Errorf("forms: reading group membership: %w", err)
	}
	groupIDs := make([]int64, 0, len(groups))
	for _, g := range groups {
		groupIDs = append(groupIDs, g.ID)
	}
	var userLevel string
	if err := s.db.GetContext(ctx, &userLevel, `
		SELECT COALESCE((SELECT level FROM form_shares
			WHERE form_id = $1 AND subject_kind = 'user' AND subject_address = $2), '')`,
		f.ID, requester); err != nil {
		return "", err
	}
	best := userLevel
	if len(groupIDs) > 0 {
		var groupLevel string
		if err := s.db.GetContext(ctx, &groupLevel, `
			SELECT COALESCE(max(CASE level WHEN 'manage' THEN 3 WHEN 'edit' THEN 2 WHEN 'fill' THEN 1 ELSE 0 END), 0)::text
			FROM form_shares
			WHERE form_id = $1 AND subject_kind = 'group' AND subject_group_id = ANY($2)`,
			f.ID, groupIDs); err != nil {
			return "", err
		}
		switch groupLevel {
		case "3":
			if shareRank(best) < shareRank(ShareManage) {
				best = ShareManage
			}
		case "2":
			if shareRank(best) < shareRank(ShareEdit) {
				best = ShareEdit
			}
		case "1":
			if shareRank(best) < shareRank(ShareFill) {
				best = ShareFill
			}
		}
	}
	return best, nil
}

func (s *Service) submissionCount(ctx context.Context, q store.Querier, formID int64) (int64, error) {
	var n int64
	err := q.GetContext(ctx, &n, `SELECT count(*) FROM form_submissions WHERE form_id = $1`, formID)
	return n, err
}

func (s *Service) view(ctx context.Context, f Form, requester string) (Form, error) {
	fields, err := s.loadFields(ctx, s.db, f.ID, false)
	if err != nil {
		return Form{}, err
	}
	level, err := s.accessLevel(ctx, f, requester)
	if err != nil {
		return Form{}, err
	}
	f.Fields = fields
	f.AccessLevel = level
	f.CanEdit = level == "owner" || shareRank(level) >= shareRank(ShareEdit)
	f.CanManage = level == "owner" || shareRank(level) >= shareRank(ShareManage)
	count, err := s.submissionCount(ctx, s.db, f.ID)
	if err != nil {
		return Form{}, err
	}
	f.SubmissionCount = count
	if f.CanManage || strings.EqualFold(f.Owner, requester) {
		shares, err := s.loadShares(ctx, s.db, f.ID)
		if err != nil {
			return Form{}, err
		}
		f.Shares = shares
	}
	if strings.EqualFold(f.Owner, requester) {
		f.PublicURL = s.publicURL + "/forms/" + f.PublicToken
		if f.OutputFileID != 0 {
			f.OutputFileURL = "/api/v1/files/files/" + strconv.FormatInt(f.OutputFileID, 10) + "/download"
		}
	} else {
		f.PublicToken = ""
		f.TargetFolderID = 0
		f.OutputFileID = 0
		f.OutputName = ""
		f.Format = ""
		f.PublicEnabled = false
		f.IPLimit = 0
		f.LimitOneUser = false
		f.PublicURL = ""
		f.OutputFileURL = ""
	}
	return f, nil
}

// ListFor returns forms the caller owns and forms shared with them.
func (s *Service) ListFor(ctx context.Context, requester string) ([]Form, []Form, error) {
	requester = strings.ToLower(strings.TrimSpace(requester))
	var own []Form
	if err := s.db.SelectContext(ctx, &own, `SELECT `+formColumns+` FROM forms WHERE owner = $1 ORDER BY updated_at DESC`, requester); err != nil {
		return nil, nil, fmt.Errorf("forms: listing own forms: %w", err)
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
	shared := []Form{}
	if len(groupIDs) > 0 {
		if err := s.db.SelectContext(ctx, &shared, `
			SELECT DISTINCT `+formColumnsF+`
			FROM forms f JOIN form_shares sh ON sh.form_id = f.id
			WHERE (sh.subject_kind = 'user' AND sh.subject_address = $1)
			   OR (sh.subject_kind = 'group' AND sh.subject_group_id = ANY($2))
			ORDER BY f.updated_at DESC`, requester, groupIDs); err != nil {
			return nil, nil, fmt.Errorf("forms: listing shared forms: %w", err)
		}
	} else {
		if err := s.db.SelectContext(ctx, &shared, `
			SELECT DISTINCT `+formColumnsF+`
			FROM forms f JOIN form_shares sh ON sh.form_id = f.id
			WHERE sh.subject_kind = 'user' AND sh.subject_address = $1
			ORDER BY f.updated_at DESC`, requester); err != nil {
			return nil, nil, fmt.Errorf("forms: listing shared forms: %w", err)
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

// GetFor returns a form to its owner or one of its local recipients.
func (s *Service) GetFor(ctx context.Context, id int64, requester string) (Form, error) {
	f, err := s.loadForm(ctx, s.db, `id = $1`, id)
	if err != nil {
		return Form{}, err
	}
	level, err := s.accessLevel(ctx, f, requester)
	if err != nil {
		return Form{}, err
	}
	if level == "" {
		return Form{}, ErrNotFound
	}
	return s.view(ctx, f, requester)
}

// PublicForm is the minimal shape a public link renders: no owner, token,
// shares, output file or limits.
type PublicForm struct {
	ID              int64   `json:"id"`
	Title           string  `json:"title"`
	Description     string  `json:"description"`
	Fields          []Field `json:"fields"`
	CaptchaRequired bool    `json:"captchaRequired"`
}

// GetPublic returns the active definition of a form reachable by its public link.
func (s *Service) GetPublic(ctx context.Context, token string) (PublicForm, error) {
	f, err := s.loadForm(ctx, s.db, `public_token = $1`, strings.TrimSpace(token))
	if err != nil {
		return PublicForm{}, err
	}
	if !f.PublicEnabled {
		return PublicForm{}, ErrNotFound
	}
	fields, err := s.loadFields(ctx, s.db, f.ID, false)
	if err != nil {
		return PublicForm{}, err
	}
	return PublicForm{
		ID: f.ID, Title: f.Title, Description: f.Description,
		Fields: fields, CaptchaRequired: true,
	}, nil
}

func normaliseTitle(title string) (string, error) {
	title = strings.Join(strings.Fields(title), " ")
	if title == "" {
		return "", fmt.Errorf("%w: a form needs a title", ErrInvalid)
	}
	if len([]rune(title)) > 200 {
		return "", fmt.Errorf("%w: the title is too long", ErrInvalid)
	}
	return title, nil
}

func normaliseDescription(desc string) (string, error) {
	if strings.TrimSpace(desc) == "" {
		return "", nil
	}
	if len(desc) > 512<<10 {
		return "", fmt.Errorf("%w: the description is too large", ErrInvalid)
	}
	cleaned, err := mailfmt.CleanEditableHTML(desc)
	if err != nil {
		return "", fmt.Errorf("%w: the description is not valid HTML", ErrInvalid)
	}
	return cleaned, nil
}

func normaliseOutputName(name, format string) (string, error) {
	name = strings.TrimSpace(strings.ReplaceAll(name, "\\", "/"))
	name = path.Base(name)
	if name == "" || name == "." || name == "/" {
		name = "form-responses." + format
	}
	if len([]rune(name)) > 200 {
		return "", fmt.Errorf("%w: the output file name is too long", ErrInvalid)
	}
	ext := "." + format
	if !strings.HasSuffix(strings.ToLower(name), ext) {
		name += ext
	}
	return name, nil
}

func normaliseFormat(format string) (string, error) {
	format = strings.ToLower(strings.TrimSpace(format))
	if format == "" {
		format = "xlsx"
	}
	if format != "csv" && format != "xlsx" {
		return "", fmt.Errorf("%w: the output format must be csv or xlsx", ErrInvalid)
	}
	return format, nil
}

func normaliseFields(in []FieldInput) ([]FieldInput, error) {
	if len(in) == 0 {
		return nil, fmt.Errorf("%w: a form needs at least one field", ErrInvalid)
	}
	if len(in) > 100 {
		return nil, fmt.Errorf("%w: a form can have at most 100 fields", ErrInvalid)
	}
	out := make([]FieldInput, 0, len(in))
	for i, f := range in {
		f.Name = strings.Join(strings.Fields(f.Name), " ")
		if f.Name == "" {
			return nil, fmt.Errorf("%w: field %d needs a name", ErrInvalid, i+1)
		}
		if len([]rune(f.Name)) > 200 {
			return nil, fmt.Errorf("%w: field %d name is too long", ErrInvalid, i+1)
		}
		f.Type = strings.ToLower(strings.TrimSpace(f.Type))
		if !fieldTypes[f.Type] {
			return nil, fmt.Errorf("%w: field %q has an unknown type %q", ErrInvalid, f.Name, f.Type)
		}
		f.Placeholder = strings.TrimSpace(f.Placeholder)
		if len([]rune(f.Placeholder)) > 200 {
			return nil, fmt.Errorf("%w: field %q placeholder is too long", ErrInvalid, f.Name)
		}
		f.HelpText = strings.TrimSpace(f.HelpText)
		if len([]rune(f.HelpText)) > 1000 {
			return nil, fmt.Errorf("%w: field %q help text is too long", ErrInvalid, f.Name)
		}
		if f.Type == TypeSection {
			f.Required = false
			f.Options = []string{}
			f.Settings = map[string]any{}
			f.Condition = nil
			out = append(out, f)
			continue
		}
		if f.Condition != nil {
			f.Condition.Operator = strings.ToLower(strings.TrimSpace(f.Condition.Operator))
			f.Condition.Value = strings.TrimSpace(f.Condition.Value)
			if f.Condition.FieldID == 0 || !validOperator(f.Condition.Operator) {
				return nil, fmt.Errorf("%w: field %q has an invalid condition", ErrInvalid, f.Name)
			}
		}
		cleanOptions := make([]string, 0, len(f.Options))
		seen := map[string]bool{}
		for _, opt := range f.Options {
			opt = strings.TrimSpace(opt)
			if opt == "" || seen[opt] {
				continue
			}
			seen[opt] = true
			cleanOptions = append(cleanOptions, opt)
		}
		if choiceType(f.Type) && len(cleanOptions) < 1 {
			return nil, fmt.Errorf("%w: field %q needs at least one option", ErrInvalid, f.Name)
		}
		if len(cleanOptions) > 200 {
			return nil, fmt.Errorf("%w: field %q has too many options", ErrInvalid, f.Name)
		}
		f.Options = cleanOptions
		if f.Settings == nil {
			f.Settings = map[string]any{}
		}
		if f.Type == TypeRating {
			if _, ok := f.Settings["min"]; !ok {
				f.Settings["min"] = 1.0
			}
			if _, ok := f.Settings["max"]; !ok {
				f.Settings["max"] = 5.0
			}
		}
		if f.Type == TypeScale {
			if _, ok := f.Settings["min"]; !ok {
				f.Settings["min"] = 1.0
			}
			if _, ok := f.Settings["max"]; !ok {
				f.Settings["max"] = 10.0
			}
		}
		if min, max, ok := settingsRange(f.Settings); ok && min > max {
			return nil, fmt.Errorf("%w: field %q has min greater than max", ErrInvalid, f.Name)
		}
		out = append(out, f)
	}
	return out, nil
}

func settingsRange(settings map[string]any) (float64, float64, bool) {
	min, okMin := numberSetting(settings["min"])
	max, okMax := numberSetting(settings["max"])
	return min, max, okMin && okMax
}

func numberSetting(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	default:
		return 0, false
	}
}

func randomToken() (string, error) {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("forms: generating token: %w", err)
	}
	return hex.EncodeToString(buf[:]), nil
}

// Create stores a form, its fields and creates the output file with headers.
func (s *Service) Create(ctx context.Context, owner string, in CreateInput) (Form, error) {
	owner = strings.ToLower(strings.TrimSpace(owner))
	title, err := normaliseTitle(in.Title)
	if err != nil {
		return Form{}, err
	}
	desc, err := normaliseDescription(in.Description)
	if err != nil {
		return Form{}, err
	}
	format, err := normaliseFormat(in.Format)
	if err != nil {
		return Form{}, err
	}
	outName, err := normaliseOutputName(in.OutputName, format)
	if err != nil {
		return Form{}, err
	}
	fields, err := normaliseFields(in.Fields)
	if err != nil {
		return Form{}, err
	}
	if in.TargetFolderID <= 0 {
		return Form{}, fmt.Errorf("%w: choose a folder in Files for the output file", ErrInvalid)
	}
	if s.drive == nil {
		return Form{}, errors.New("forms: drive is not configured")
	}
	if err := s.drive.RequireWrite(ctx, owner, in.TargetFolderID); err != nil {
		return Form{}, fmt.Errorf("%w: the output folder is not writable", ErrDenied)
	}
	if _, err := s.drive.LookupByName(ctx, in.TargetFolderID, outName); err == nil {
		return Form{}, fmt.Errorf("%w: a file named %q already exists in that folder", ErrConflict, outName)
	} else if !errors.Is(err, files.ErrNotFound) {
		return Form{}, err
	}
	if in.IPLimit < 0 {
		return Form{}, fmt.Errorf("%w: the per-IP limit cannot be negative", ErrInvalid)
	}
	if in.IPLimit > 100000 {
		return Form{}, fmt.Errorf("%w: the per-IP limit is too large", ErrInvalid)
	}
	token, err := randomToken()
	if err != nil {
		return Form{}, err
	}
	var formID int64
	err = store.InTx(ctx, s.db, func(tx *sqlx.Tx) error {
		if _, err := tx.ExecContext(ctx,
			`SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "forms:"+owner); err != nil {
			return err
		}
		var owned int
		if err := tx.GetContext(ctx, &owned, `SELECT count(*) FROM forms WHERE owner = $1`, owner); err != nil {
			return err
		}
		if owned >= MaxFormsPerOwner {
			return fmt.Errorf("%w: you already have %d forms (the limit is %d)", ErrLimit, owned, MaxFormsPerOwner)
		}
		err := tx.QueryRowxContext(ctx, `
			INSERT INTO forms (public_token, owner, title, description, target_folder_id,
				output_name, format, public_enabled, limit_one_user, ip_limit)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
			RETURNING id`,
			token, owner, title, desc, in.TargetFolderID, outName, format,
			in.PublicEnabled, in.LimitOneUser, in.IPLimit).Scan(&formID)
		if err != nil {
			return fmt.Errorf("forms: creating form: %w", err)
		}
		idMap := make(map[int64]int64, len(fields))
		finalFields := make([]FieldInput, len(fields))
		for i, f := range fields {
			id, err := insertField(ctx, tx, formID, f, i)
			if err != nil {
				return err
			}
			idMap[f.ID] = id
			f.ID = id
			finalFields[i] = f
		}
		return s.persistConditions(ctx, tx, formID, finalFields, idMap)
	})
	if err != nil {
		return Form{}, err
	}
	f, err := s.loadForm(ctx, s.db, `id = $1`, formID)
	if err != nil {
		_, _ = s.db.ExecContext(ctx, `DELETE FROM forms WHERE id = $1`, formID)
		return Form{}, err
	}
	// Create the empty output file immediately so the destination exists in
	// Files from the moment the form is created.
	if err := s.regenerateOutputLocked(ctx, &f); err != nil {
		_, _ = s.db.ExecContext(ctx, `DELETE FROM forms WHERE id = $1`, formID)
		return Form{}, err
	}
	f, err = s.loadForm(ctx, s.db, `id = $1`, formID)
	if err != nil {
		return Form{}, err
	}
	return s.view(ctx, f, owner)
}

func insertField(ctx context.Context, q store.Querier, formID int64, f FieldInput, position int) (int64, error) {
	opts := f.Options
	if opts == nil {
		opts = []string{}
	}
	settings := f.Settings
	if settings == nil {
		settings = map[string]any{}
	}
	optsJSON, err := jsonMarshal(opts)
	if err != nil {
		return 0, err
	}
	settingsJSON, err := jsonMarshal(settings)
	if err != nil {
		return 0, err
	}
	var id int64
	err = q.QueryRowxContext(ctx, `
		INSERT INTO form_fields (form_id, name, type, required, placeholder, help_text, options, settings, position)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9) RETURNING id`,
		formID, f.Name, f.Type, f.Required, f.Placeholder, f.HelpText, optsJSON, settingsJSON, position).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("forms: creating field: %w", err)
	}
	return id, nil
}

func optionContains(options []string, value string) bool {
	for _, opt := range options {
		if opt == value {
			return true
		}
	}
	return false
}

func (s *Service) persistConditions(ctx context.Context, q store.Querier, formID int64,
	fields []FieldInput, idMap map[int64]int64) error {
	byID := make(map[int64]FieldInput, len(fields))
	for _, f := range fields {
		byID[f.ID] = f
	}
	for _, f := range fields {
		if f.Type == TypeSection || f.Condition == nil || f.Condition.FieldID == 0 {
			continue
		}
		targetID, ok := idMap[f.Condition.FieldID]
		if !ok {
			targetID = f.Condition.FieldID
		}
		target, ok := byID[targetID]
		if !ok {
			return fmt.Errorf("%w: field %q depends on a field that is not on the form", ErrInvalid, f.Name)
		}
		if targetID == f.ID {
			return fmt.Errorf("%w: field %q cannot depend on itself", ErrInvalid, f.Name)
		}
		if !conditionTargetType(target.Type) {
			return fmt.Errorf("%w: field %q may only depend on a checkbox or choice field", ErrInvalid, f.Name)
		}
		cond := *f.Condition
		cond.FieldID = targetID
		switch target.Type {
		case TypeCheckbox:
			if cond.Operator != "checked" && cond.Operator != "unchecked" {
				return fmt.Errorf("%w: field %q needs checked or unchecked for a checkbox", ErrInvalid, f.Name)
			}
			cond.Value = ""
		case TypeRadio, TypeSelect:
			if cond.Operator != "equals" && cond.Operator != "not_equals" {
				return fmt.Errorf("%w: field %q needs equals or not_equals for this choice field", ErrInvalid, f.Name)
			}
			if !optionContains(target.Options, cond.Value) {
				return fmt.Errorf("%w: field %q depends on an option that does not exist", ErrInvalid, f.Name)
			}
		case TypeCheckboxes:
			if cond.Operator != "includes" && cond.Operator != "not_includes" {
				return fmt.Errorf("%w: field %q needs includes or not_includes for checkboxes", ErrInvalid, f.Name)
			}
			if !optionContains(target.Options, cond.Value) {
				return fmt.Errorf("%w: field %q depends on an option that does not exist", ErrInvalid, f.Name)
			}
		}
		raw, err := jsonMarshal(cond)
		if err != nil {
			return err
		}
		if _, err := q.ExecContext(ctx,
			`UPDATE form_fields SET condition = $2 WHERE id = $1 AND form_id = $3`,
			f.ID, raw, formID); err != nil {
			return fmt.Errorf("forms: saving field condition: %w", err)
		}
	}
	return nil
}

// Update edits a form's content, settings and active field list. Existing
// fields are matched by id, removed fields are soft-deleted and new fields are
// inserted; the output file is regenerated when the schema changes.
func (s *Service) Update(ctx context.Context, owner string, id int64, in UpdateInput) (Form, error) {
	owner = strings.ToLower(strings.TrimSpace(owner))
	f, err := s.loadForm(ctx, s.db, `id = $1`, id)
	if err != nil {
		return Form{}, err
	}
	level, err := s.accessLevel(ctx, f, owner)
	if err != nil {
		return Form{}, err
	}
	if level != "owner" && shareRank(level) < shareRank(ShareEdit) {
		return Form{}, ErrDenied
	}
	title, err := normaliseTitle(in.Title)
	if err != nil {
		return Form{}, err
	}
	desc, err := normaliseDescription(in.Description)
	if err != nil {
		return Form{}, err
	}
	fields, err := normaliseFields(in.Fields)
	if err != nil {
		return Form{}, err
	}
	publicEnabled := f.PublicEnabled
	if in.PublicEnabled != nil {
		publicEnabled = *in.PublicEnabled
	}
	limitOne := f.LimitOneUser
	if in.LimitOneUser != nil {
		limitOne = *in.LimitOneUser
	}
	ipLimit := f.IPLimit
	if in.IPLimit != nil {
		ipLimit = *in.IPLimit
	}
	if ipLimit < 0 || ipLimit > 100000 {
		return Form{}, fmt.Errorf("%w: the per-IP limit is out of range", ErrInvalid)
	}
	lock := s.formLock(id)
	lock.Lock()
	defer lock.Unlock()
	err = store.InTx(ctx, s.db, func(tx *sqlx.Tx) error {
		if _, err := tx.ExecContext(ctx, `
			UPDATE forms SET title=$2, description=$3, public_enabled=$4,
				limit_one_user=$5, ip_limit=$6, updated_at=now()
			WHERE id=$1`, id, title, desc, publicEnabled, limitOne, ipLimit); err != nil {
			return fmt.Errorf("forms: updating form: %w", err)
		}
		existing, err := s.loadFields(ctx, tx, id, true)
		if err != nil {
			return err
		}
		keep := make(map[int64]bool, len(fields))
		idMap := make(map[int64]int64, len(fields))
		finalFields := make([]FieldInput, len(fields))
		for i, fi := range fields {
			if fi.ID > 0 {
				found := false
				for _, ef := range existing {
					if ef.ID == fi.ID {
						found = true
						break
					}
				}
				if !found {
					return fmt.Errorf("%w: field %d does not belong to this form", ErrInvalid, fi.ID)
				}
				keep[fi.ID] = true
				idMap[fi.ID] = fi.ID
				optsJSON, err := jsonMarshal(fi.Options)
				if err != nil {
					return err
				}
				settingsJSON, err := jsonMarshal(fi.Settings)
				if err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, `
					UPDATE form_fields SET name=$2, type=$3, required=$4, placeholder=$5,
						help_text=$6, options=$7, settings=$8, condition=NULL, position=$9,
						deleted_at=NULL, updated_at=now()
					WHERE id=$1 AND form_id=$10`,
					fi.ID, fi.Name, fi.Type, fi.Required, fi.Placeholder, fi.HelpText,
					optsJSON, settingsJSON, i, id); err != nil {
					return fmt.Errorf("forms: updating field: %w", err)
				}
				finalFields[i] = fi
			} else {
				newID, err := insertField(ctx, tx, id, fi, i)
				if err != nil {
					return err
				}
				idMap[fi.ID] = newID
				fi.ID = newID
				finalFields[i] = fi
			}
		}
		for _, ef := range existing {
			if !keep[ef.ID] && ef.DeletedAt == nil {
				if _, err := tx.ExecContext(ctx, `UPDATE form_fields SET deleted_at=now(), updated_at=now() WHERE id=$1`, ef.ID); err != nil {
					return fmt.Errorf("forms: deleting field: %w", err)
				}
			}
		}
		return s.persistConditions(ctx, tx, id, finalFields, idMap)
	})
	if err != nil {
		return Form{}, err
	}
	f, err = s.loadForm(ctx, s.db, `id = $1`, id)
	if err != nil {
		return Form{}, err
	}
	if err := s.regenerateOutputLocked(ctx, &f); err != nil {
		return Form{}, err
	}
	f, err = s.loadForm(ctx, s.db, `id = $1`, id)
	if err != nil {
		return Form{}, err
	}
	return s.view(ctx, f, owner)
}

// Delete removes a form and its submissions. The output file already in Files
// is left in place.
func (s *Service) Delete(ctx context.Context, owner string, id int64) error {
	owner = strings.ToLower(strings.TrimSpace(owner))
	f, err := s.loadForm(ctx, s.db, `id = $1`, id)
	if err != nil {
		return err
	}
	if !strings.EqualFold(f.Owner, owner) {
		return ErrDenied
	}
	_, err = s.db.ExecContext(ctx, `DELETE FROM forms WHERE id = $1`, id)
	return err
}

// AddShare shares a form with a local user or an organization group. Posting
// the same subject again updates its permission level.
func (s *Service) AddShare(ctx context.Context, actor string, id int64, subjectKind string, address string, groupID int64, level string) (Form, error) {
	f, err := s.loadForm(ctx, s.db, `id = $1`, id)
	if err != nil {
		return Form{}, err
	}
	actorLevel, err := s.accessLevel(ctx, f, actor)
	if err != nil {
		return Form{}, err
	}
	if actorLevel != "owner" && shareRank(actorLevel) < shareRank(ShareManage) {
		return Form{}, ErrDenied
	}
	subjectKind = strings.ToLower(strings.TrimSpace(subjectKind))
	level = strings.ToLower(strings.TrimSpace(level))
	if level == "" {
		level = ShareFill
	}
	if shareRank(level) == 0 {
		return Form{}, fmt.Errorf("%w: the permission must be fill, edit or manage", ErrInvalid)
	}
	switch subjectKind {
	case "user":
		parsed, err := mail.ParseAddress(strings.TrimSpace(address))
		if err != nil || parsed.Address == "" {
			return Form{}, fmt.Errorf("%w: %q is not an email address", ErrInvalid, address)
		}
		addr := strings.ToLower(parsed.Address)
		if _, err := store.LoadPrincipal(ctx, s.db, addr); err != nil {
			return Form{}, fmt.Errorf("%w: %s is not a local user", ErrInvalid, addr)
		}
		if _, err := s.db.ExecContext(ctx, `
			INSERT INTO form_shares (form_id, subject_kind, subject_address, level)
			VALUES ($1, 'user', $2, $3)
			ON CONFLICT (form_id, subject_address) WHERE subject_kind = 'user'
			DO UPDATE SET level = EXCLUDED.level`, id, addr, level); err != nil {
			return Form{}, fmt.Errorf("forms: sharing form: %w", err)
		}
	case "group":
		if groupID <= 0 {
			return Form{}, fmt.Errorf("%w: choose a group to share with", ErrInvalid)
		}
		group, err := store.NewGroups().Get(ctx, s.db, groupID)
		if err != nil {
			return Form{}, fmt.Errorf("%w: no such group", ErrInvalid)
		}
		membership, err := store.NewWorkgroups().MembershipForAddress(ctx, s.db, f.Owner)
		if err != nil || membership.Workgroup.ID != group.WorkgroupID {
			return Form{}, fmt.Errorf("%w: that group is not in the form owner's organization", ErrInvalid)
		}
		if _, err := s.db.ExecContext(ctx, `
			INSERT INTO form_shares (form_id, subject_kind, subject_group_id, level)
			VALUES ($1, 'group', $2, $3)
			ON CONFLICT (form_id, subject_group_id) WHERE subject_kind = 'group'
			DO UPDATE SET level = EXCLUDED.level`, id, groupID, level); err != nil {
			return Form{}, fmt.Errorf("forms: sharing form: %w", err)
		}
	default:
		return Form{}, fmt.Errorf("%w: the share subject must be user or group", ErrInvalid)
	}
	return s.GetFor(ctx, id, actor)
}

// RemoveShare revokes one share.
func (s *Service) RemoveShare(ctx context.Context, actor string, id, shareID int64) (Form, error) {
	f, err := s.loadForm(ctx, s.db, `id = $1`, id)
	if err != nil {
		return Form{}, err
	}
	actorLevel, err := s.accessLevel(ctx, f, actor)
	if err != nil {
		return Form{}, err
	}
	if actorLevel != "owner" && shareRank(actorLevel) < shareRank(ShareManage) {
		return Form{}, ErrDenied
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM form_shares WHERE id = $1 AND form_id = $2`, shareID, id)
	if err != nil {
		return Form{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Form{}, ErrNotFound
	}
	return s.GetFor(ctx, id, actor)
}

// Submissions returns every response of a form to its owner or a manager.
func (s *Service) Submissions(ctx context.Context, actor string, id int64) ([]Submission, error) {
	f, err := s.loadForm(ctx, s.db, `id = $1`, id)
	if err != nil {
		return nil, err
	}
	level, err := s.accessLevel(ctx, f, actor)
	if err != nil {
		return nil, err
	}
	if level != "owner" && shareRank(level) < shareRank(ShareManage) {
		return nil, ErrDenied
	}
	return s.loadSubmissions(ctx, s.db, id)
}

func (s *Service) loadSubmissions(ctx context.Context, q store.Querier, formID int64) ([]Submission, error) {
	rows, err := q.QueryxContext(ctx, `
		SELECT id, submitted_by::text, ip, data, created_at
		FROM form_submissions WHERE form_id = $1 ORDER BY id ASC`, formID)
	if err != nil {
		return nil, fmt.Errorf("forms: loading submissions: %w", err)
	}
	defer rows.Close()
	out := make([]Submission, 0)
	for rows.Next() {
		var sub Submission
		var raw []byte
		if err := rows.Scan(&sub.ID, &sub.SubmittedBy, &sub.IP, &raw, &sub.CreatedAt); err != nil {
			return nil, err
		}
		sub.Data = map[string]any{}
		if len(raw) > 0 {
			_ = jsonUnmarshal(raw, &sub.Data)
		}
		out = append(out, sub)
	}
	return out, rows.Err()
}

// SubmitAuth records a signed-in user's response. Only the owner or a shared
// local recipient may answer; when the default limit is on, a user may submit
// once per form.
func (s *Service) SubmitAuth(ctx context.Context, formID int64, address, ip string, answers map[string]any) error {
	address = strings.ToLower(strings.TrimSpace(address))
	return s.Submit(ctx, formID, address, ip, answers)
}

// SubmitPublic records an anonymous response through the public link and
// enforces the per-IP limit configured by the creator.
func (s *Service) SubmitPublic(ctx context.Context, token, ip string, answers map[string]any) error {
	f, err := s.loadForm(ctx, s.db, `public_token = $1`, strings.TrimSpace(token))
	if err != nil {
		return err
	}
	if !f.PublicEnabled {
		return ErrNotFound
	}
	return s.Submit(ctx, f.ID, "", ip, answers)
}

// Submit is the shared implementation for both signed-in and public answers.
func (s *Service) Submit(ctx context.Context, formID int64, submitter, ip string, answers map[string]any) error {
	lock := s.formLock(formID)
	lock.Lock()
	defer lock.Unlock()

	f, err := s.loadForm(ctx, s.db, `id = $1`, formID)
	if err != nil {
		return err
	}
	if submitter != "" && !strings.EqualFold(f.Owner, submitter) {
		level, err := s.accessLevel(ctx, f, submitter)
		if err != nil {
			return err
		}
		if shareRank(level) == 0 {
			return ErrDenied
		}
	}
	if submitter == "" && !f.PublicEnabled {
		return ErrNotFound
	}
	fields, err := s.loadFields(ctx, s.db, f.ID, false)
	if err != nil {
		return err
	}
	clean, err := validateAnswers(fields, answers)
	if err != nil {
		return err
	}
	if submitter != "" && f.LimitOneUser {
		var n int64
		if err := s.db.GetContext(ctx, &n, `SELECT count(*) FROM form_submissions WHERE form_id = $1 AND submitted_by = $2`, f.ID, submitter); err != nil {
			return err
		}
		if n > 0 {
			return fmt.Errorf("%w: you have already submitted this form", ErrLimit)
		}
	}
	if submitter == "" && f.IPLimit > 0 {
		var n int64
		if err := s.db.GetContext(ctx, &n, `SELECT count(*) FROM form_submissions WHERE form_id = $1 AND submitted_by = '' AND ip = $2`, f.ID, ip); err != nil {
			return err
		}
		if n >= int64(f.IPLimit) {
			return fmt.Errorf("%w: this address has reached the submission limit", ErrLimit)
		}
	}
	var total int64
	if err := s.db.GetContext(ctx, &total, `SELECT count(*) FROM form_submissions WHERE form_id = $1`, f.ID); err != nil {
		return err
	}
	if total >= MaxSubmissionsPerForm {
		return fmt.Errorf("%w: this form has reached its response limit", ErrLimit)
	}
	dataJSON, err := jsonMarshal(clean)
	if err != nil {
		return err
	}
	var subID int64
	err = s.db.QueryRowxContext(ctx, `
		INSERT INTO form_submissions (form_id, submitted_by, ip, data)
		VALUES ($1, $2, $3, $4) RETURNING id`, f.ID, submitter, ip, dataJSON).Scan(&subID)
	if err != nil {
		return fmt.Errorf("forms: storing submission: %w", err)
	}
	if err := s.regenerateOutputLocked(ctx, &f); err != nil {
		_, _ = s.db.ExecContext(ctx, `DELETE FROM form_submissions WHERE id = $1`, subID)
		return err
	}
	return nil
}

func conditionMet(cond *Condition, fields []Field, answers map[string]any) bool {
	if cond == nil {
		return true
	}
	var target *Field
	for i := range fields {
		if fields[i].ID == cond.FieldID {
			target = &fields[i]
			break
		}
	}
	if target == nil {
		return true
	}
	raw, ok := answers[strconv.FormatInt(target.ID, 10)]
	if !ok || raw == nil {
		return cond.Operator == "unchecked" || cond.Operator == "not_equals" ||
			cond.Operator == "not_includes"
	}
	switch cond.Operator {
	case "checked":
		v, _ := raw.(bool)
		return v
	case "unchecked":
		v, _ := raw.(bool)
		return !v
	case "equals":
		v, _ := raw.(string)
		return v == cond.Value
	case "not_equals":
		v, _ := raw.(string)
		return v != cond.Value
	case "includes":
		return rawHasString(raw, cond.Value)
	case "not_includes":
		return !rawHasString(raw, cond.Value)
	default:
		return true
	}
}

func rawHasString(raw any, want string) bool {
	switch v := raw.(type) {
	case string:
		return v == want
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok && s == want {
				return true
			}
		}
	case []string:
		for _, s := range v {
			if s == want {
				return true
			}
		}
	}
	return false
}

func fieldVisible(f Field, fields []Field, answers map[string]any, seen map[int64]bool) bool {
	if f.Type == TypeSection || f.Condition == nil {
		return true
	}
	if seen[f.ID] {
		return false
	}
	seen[f.ID] = true
	defer delete(seen, f.ID)
	var target *Field
	for i := range fields {
		if fields[i].ID == f.Condition.FieldID {
			target = &fields[i]
			break
		}
	}
	if target == nil {
		return true
	}
	if !fieldVisible(*target, fields, answers, seen) {
		return false
	}
	return conditionMet(f.Condition, fields, answers)
}

func validateAnswers(fields []Field, answers map[string]any) (map[string]any, error) {
	out := make(map[string]any, len(fields))
	for _, f := range fields {
		if f.Type == TypeSection {
			continue
		}
		if !fieldVisible(f, fields, answers, map[int64]bool{}) {
			continue
		}
		key := strconv.FormatInt(f.ID, 10)
		raw, present := answers[key]
		if !present || raw == nil {
			if f.Required {
				return nil, fmt.Errorf("%w: %s is required", ErrInvalid, f.Name)
			}
			continue
		}
		val, present, err := validateValue(f, raw)
		if err != nil {
			return nil, err
		}
		if !present {
			if f.Required {
				return nil, fmt.Errorf("%w: %s is required", ErrInvalid, f.Name)
			}
			continue
		}
		out[key] = val
	}
	return out, nil
}

func validateValue(f Field, raw any) (any, bool, error) {
	switch f.Type {
	case TypeCheckbox:
		v, ok := raw.(bool)
		if !ok {
			return nil, false, fmt.Errorf("%w: %s must be true or false", ErrInvalid, f.Name)
		}
		if !v {
			return nil, f.Required, nil
		}
		return true, true, nil
	case TypeCheckboxes:
		list, ok := raw.([]any)
		if !ok {
			if ss, ok2 := raw.([]string); ok2 {
				list = make([]any, len(ss))
				for i := range ss {
					list[i] = ss[i]
				}
			} else {
				return nil, false, fmt.Errorf("%w: %s must be a list", ErrInvalid, f.Name)
			}
		}
		allowed := map[string]bool{}
		for _, opt := range f.Options {
			allowed[opt] = true
		}
		out := make([]string, 0, len(list))
		for _, item := range list {
			s, ok := item.(string)
			if !ok || !allowed[s] {
				return nil, false, fmt.Errorf("%w: %s has an invalid choice", ErrInvalid, f.Name)
			}
			out = append(out, s)
		}
		if len(out) == 0 {
			return nil, f.Required, nil
		}
		return out, true, nil
	case TypeRadio, TypeSelect:
		s, ok := raw.(string)
		if !ok {
			return nil, false, fmt.Errorf("%w: %s must be text", ErrInvalid, f.Name)
		}
		s = strings.TrimSpace(s)
		if s == "" {
			return nil, f.Required, nil
		}
		for _, opt := range f.Options {
			if opt == s {
				return s, true, nil
			}
		}
		return nil, false, fmt.Errorf("%w: %s has an invalid choice", ErrInvalid, f.Name)
	case TypeNumber, TypeRating, TypeScale:
		var n float64
		switch v := raw.(type) {
		case float64:
			n = v
		case int:
			n = float64(v)
		case string:
			parsed, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
			if err != nil {
				return nil, false, fmt.Errorf("%w: %s must be a number", ErrInvalid, f.Name)
			}
			n = parsed
		default:
			return nil, false, fmt.Errorf("%w: %s must be a number", ErrInvalid, f.Name)
		}
		if min, max, ok := settingsRange(f.Settings); ok {
			if n < min || n > max {
				return nil, false, fmt.Errorf("%w: %s must be between %v and %v", ErrInvalid, f.Name, min, max)
			}
		}
		return n, true, nil
	default:
		s, ok := raw.(string)
		if !ok {
			return nil, false, fmt.Errorf("%w: %s must be text", ErrInvalid, f.Name)
		}
		s = strings.TrimSpace(s)
		if len(s) > 10000 {
			return nil, false, fmt.Errorf("%w: %s is too long", ErrInvalid, f.Name)
		}
		if s == "" {
			return nil, f.Required, nil
		}
		switch f.Type {
		case TypeEmail:
			parsed, err := mail.ParseAddress(s)
			if err != nil || parsed.Address != s {
				return nil, false, fmt.Errorf("%w: %s must be an email address", ErrInvalid, f.Name)
			}
		case TypeURL:
			u, err := url.Parse(s)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
				return nil, false, fmt.Errorf("%w: %s must be an http(s) URL", ErrInvalid, f.Name)
			}
		case TypeDate:
			if _, err := time.Parse("2006-01-02", s); err != nil {
				return nil, false, fmt.Errorf("%w: %s must be a date", ErrInvalid, f.Name)
			}
		case TypeTime:
			if _, err := time.Parse("15:04", s); err != nil {
				return nil, false, fmt.Errorf("%w: %s must be a time", ErrInvalid, f.Name)
			}
		case TypeDateTime:
			if _, err := time.Parse("2006-01-02T15:04", s); err != nil {
				if _, err2 := time.Parse(time.RFC3339, s); err2 != nil {
					return nil, false, fmt.Errorf("%w: %s must be a date and time", ErrInvalid, f.Name)
				}
			}
		}
		return s, true, nil
	}
}

// regenerateOutputLocked rewrites the whole output file from the current
// columns and submissions. The caller must hold the form lock or be in Create.
func (s *Service) regenerateOutputLocked(ctx context.Context, f *Form) error {
	fields, err := s.loadFields(ctx, s.db, f.ID, true)
	if err != nil {
		return err
	}
	subs, err := s.loadSubmissions(ctx, s.db, f.ID)
	if err != nil {
		return err
	}
	columns := outputColumns(fields)
	rows := make([][]string, 0, len(subs))
	for _, sub := range subs {
		row := make([]string, len(columns))
		for i, col := range columns {
			switch col.key {
			case "meta:submitted_at":
				row[i] = sub.CreatedAt.UTC().Format(time.RFC3339)
			case "meta:submitted_by":
				row[i] = sub.SubmittedBy
			case "meta:ip":
				row[i] = sub.IP
			default:
				if v, ok := sub.Data[col.key]; ok {
					row[i] = formatValue(v)
				}
			}
		}
		rows = append(rows, row)
	}
	var data []byte
	var mime string
	if f.Format == "csv" {
		data, mime, err = renderCSV(columns, rows)
	} else {
		data, mime, err = renderXLSX(columns, rows)
	}
	if err != nil {
		return err
	}
	if s.drive == nil {
		return errors.New("forms: drive is not configured")
	}
	if f.OutputFileID != 0 {
		if _, rerr := s.drive.Replace(ctx, f.Owner, f.OutputFileID, mime, data, nil); rerr == nil {
			return nil
		} else if !errors.Is(rerr, files.ErrNotFound) && !errors.Is(rerr, files.ErrDenied) {
			return rerr
		}
	}
	// The output file was moved/trashed or never existed: create it (or
	// replace an existing same-named file) in the chosen folder.
	if existing, lerr := s.drive.LookupByName(ctx, f.TargetFolderID, f.OutputName); lerr == nil {
		nf, rerr := s.drive.Replace(ctx, f.Owner, existing.ID, mime, data, nil)
		if rerr != nil {
			return rerr
		}
		_, err = s.db.ExecContext(ctx, `UPDATE forms SET output_file_id=$2 WHERE id=$1`, f.ID, nf.ID)
		f.OutputFileID = nf.ID
		return err
	}
	nf, err := s.drive.Upload(ctx, f.Owner, f.TargetFolderID, f.OutputName, mime, data)
	if err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE forms SET output_file_id=$2 WHERE id=$1`, f.ID, nf.ID); err != nil {
		return err
	}
	f.OutputFileID = nf.ID
	return nil
}

type outputColumn struct {
	key    string
	header string
}

func outputColumns(fields []Field) []outputColumn {
	cols := []outputColumn{
		{key: "meta:submitted_at", header: "Submitted at"},
		{key: "meta:submitted_by", header: "Submitted by"},
		{key: "meta:ip", header: "IP address"},
	}
	for _, f := range fields {
		if f.Type == TypeSection {
			continue
		}
		cols = append(cols, outputColumn{key: strconv.FormatInt(f.ID, 10), header: f.Name})
	}
	return cols
}

func formatValue(v any) string {
	switch val := v.(type) {
	case nil:
		return ""
	case string:
		return val
	case bool:
		if val {
			return "Yes"
		}
		return "No"
	case float64:
		return strconv.FormatFloat(val, 'f', -1, 64)
	case float32:
		return strconv.FormatFloat(float64(val), 'f', -1, 32)
	case int:
		return strconv.Itoa(val)
	case int64:
		return strconv.FormatInt(val, 10)
	case []any:
		parts := make([]string, 0, len(val))
		for _, item := range val {
			parts = append(parts, formatValue(item))
		}
		return strings.Join(parts, ", ")
	case []string:
		return strings.Join(val, ", ")
	default:
		return fmt.Sprint(val)
	}
}

func renderCSV(columns []outputColumn, rows [][]string) ([]byte, string, error) {
	var b strings.Builder
	w := csv.NewWriter(&b)
	header := make([]string, len(columns))
	for i, c := range columns {
		header[i] = c.header
	}
	if err := w.Write(header); err != nil {
		return nil, "", err
	}
	for _, row := range rows {
		if err := w.Write(row); err != nil {
			return nil, "", err
		}
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return nil, "", err
	}
	return []byte(b.String()), "text/csv; charset=utf-8", nil
}
