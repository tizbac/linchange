// Package contacts owns address books and the cards in them.
//
// The card is stored as a vCard, because that is what a CardDAV client reads
// and writes; the columns beside it are a searchable projection, rebuilt from
// the card whenever it changes. One representation cannot drift from the other
// when there is only one representation, and the projection is derived.
//
// The package also answers the two questions the mail path asks: who is this
// address, for autocomplete, and what is their name, for a contact that was
// added by writing to them before anybody knew it.
package contacts

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/emersion/go-vcard"
	"github.com/jmoiron/sqlx"

	"github.com/linchange/linchange/internal/store"
)

// ErrInvalid is a request the caller can fix: a book with no name, a card with
// no identity.
var ErrInvalid = errors.New("contacts: invalid request")

// ErrDenied is a card or book the caller may read but not change.
var ErrDenied = errors.New("contacts: denied")

// ErrNotFound is a missing book, card or offer.
var ErrNotFound = errors.New("contacts: not found")

const (
	maxBookName = 120
	maxCardSize = 64 * 1024
)

// Email is one address on a card.
type Email struct {
	Type  string `json:"type,omitempty"`
	Value string `json:"value"`
}

// Phone is one telephone number on a card.
type Phone struct {
	Type  string `json:"type,omitempty"`
	Value string `json:"value"`
}

// Postal is one postal address on a card.
type Postal struct {
	Type       string `json:"type,omitempty"`
	Street     string `json:"street,omitempty"`
	City       string `json:"city,omitempty"`
	Region     string `json:"region,omitempty"`
	PostalCode string `json:"postalCode,omitempty"`
	Country    string `json:"country,omitempty"`
}

// Input is a card as the web form describes it.
type Input struct {
	DisplayName  string   `json:"displayName"`
	FirstName    string   `json:"firstName,omitempty"`
	LastName     string   `json:"lastName,omitempty"`
	Emails       []Email  `json:"emails,omitempty"`
	Phones       []Phone  `json:"phones,omitempty"`
	Organization string   `json:"organization,omitempty"`
	Department   string   `json:"department,omitempty"`
	Title        string   `json:"title,omitempty"`
	Addresses    []Postal `json:"addresses,omitempty"`
	Website      string   `json:"website,omitempty"`
	Notes        string   `json:"notes,omitempty"`
	Birthday     string   `json:"birthday,omitempty"`
}

// Entry is a card as the web client reads it.
type Entry struct {
	ID           int64     `json:"id"`
	BookID       int64     `json:"bookId"`
	UID          string    `json:"uid"`
	DisplayName  string    `json:"displayName"`
	FirstName    string    `json:"firstName,omitempty"`
	LastName     string    `json:"lastName,omitempty"`
	Emails       []Email   `json:"emails,omitempty"`
	Phones       []Phone   `json:"phones,omitempty"`
	Organization string    `json:"organization,omitempty"`
	Department   string    `json:"department,omitempty"`
	Title        string    `json:"title,omitempty"`
	Addresses    []Postal  `json:"addresses,omitempty"`
	Website      string    `json:"website,omitempty"`
	Notes        string    `json:"notes,omitempty"`
	Birthday     string    `json:"birthday,omitempty"`
	VCard        string    `json:"vcard,omitempty"`
	CreatedAt    time.Time `json:"createdAt"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

// Suggestion is one autocomplete candidate, carrying the book it came from so
// the person choosing can tell their own contact from the company directory.
type Suggestion struct {
	Address     string `json:"address"`
	DisplayName string `json:"displayName,omitempty"`
	Source      string `json:"source"`
	Scope       string `json:"scope"`
	BookID      int64  `json:"bookId"`
}

// Recipient is one address a sent message was addressed to.
type Recipient struct {
	Address string
	Name    string
}

// Service owns address books and cards.
type Service struct {
	db    *sqlx.DB
	books *store.AddressBooks
	// addresses is the composer's autocomplete cache: the addresses the caller
	// has seen across its own mail. The books answer "who do I know"; the
	// cache answers "who do I write to", and Suggest merges the two.
	addresses *store.AddressCache
	log       *slog.Logger
}

// New builds the service.
func New(db *sqlx.DB, log *slog.Logger) *Service {
	if log == nil {
		log = slog.Default()
	}
	return &Service{db: db, books: store.NewAddressBooks(), addresses: store.NewAddressCache(), log: log}
}

// EnsurePersonal returns the caller's personal book, creating it if needed.
func (s *Service) EnsurePersonal(ctx context.Context, owner string) (store.AddressBook, error) {
	return s.books.EnsurePersonal(ctx, s.db, owner)
}

const (
	organizationBookName = "Organization directory"
	organizationBookSlug = "directory"
)

// EnsureOrganization returns the workgroup's directory, creating it on first
// use. The first administrator to need one is recorded as its owner, but the
// book is read-only for every member: its cards come from the organization's
// accounts, not from editing the address book.
func (s *Service) EnsureOrganization(ctx context.Context, owner string, workgroupID int64) (store.AddressBook, error) {
	return s.books.EnsureOrganization(ctx, s.db, owner, workgroupID, organizationBookName, organizationBookSlug)
}

// UpsertOrganizationPerson puts a user in the organization directory, or
// refreshes the card that is already there.
//
// It is the write behind user creation: the directory is the answer to "who is
// in the organization", and an account that exists without a card is a person
// the directory cannot name. A phone number given at creation is kept on the
// card, because that is where the organization's address book keeps it.
func (s *Service) UpsertOrganizationPerson(ctx context.Context, actor string, workgroupID int64, address, displayName, phone string) error {
	address = strings.ToLower(strings.TrimSpace(address))
	displayName = strings.TrimSpace(displayName)
	phone = strings.TrimSpace(phone)
	book, err := s.EnsureOrganization(ctx, actor, workgroupID)
	if err != nil {
		return err
	}
	company := ""
	if wg, err := store.NewWorkgroups().Get(ctx, s.db, workgroupID); err == nil {
		company = strings.TrimSpace(wg.DisplayName)
		if company == "" {
			company = strings.TrimSpace(wg.Name)
		}
	}

	existing, findErr := s.books.FindContactByEmail(ctx, s.db, book.ID, address)
	if findErr == nil {
		// Keep the other fields somebody may have put on the card; only the
		// name, the address and the phone are the user record's to update.
		card, err := decodeCard(existing.VCard)
		if err != nil {
			return err
		}
		if displayName != "" {
			card.SetValue(vcard.FieldFormattedName, displayName)
		}
		if phone != "" {
			card.Set(vcard.FieldTelephone, &vcard.Field{
				Value:  phone,
				Params: vcard.Params{vcard.ParamType: []string{vcard.TypeWork}},
			})
		}
		if card.PreferredValue(vcard.FieldEmail) == "" {
			card.SetValue(vcard.FieldEmail, address)
		}
		if card.Value(vcard.FieldOrganization) == "" && company != "" {
			card.SetValue(vcard.FieldOrganization, company)
		}
		row, err := rowFromCard(book.ID, card)
		if err != nil {
			return err
		}
		row.ID = existing.ID
		_, err = s.books.UpdateContact(ctx, s.db, row)
		return err
	}
	if !errors.Is(findErr, store.ErrNotFound) {
		return findErr
	}

	input := Input{DisplayName: displayName, Emails: []Email{{Type: "work", Value: address}}}
	if phone != "" {
		input.Phones = []Phone{{Type: "work", Value: phone}}
	}
	if company != "" {
		input.Organization = company
	}
	card, err := buildCard(input, newUID())
	if err != nil {
		return err
	}
	row, err := rowFromCard(book.ID, card)
	if err != nil {
		return err
	}
	_, err = s.books.CreateContact(ctx, s.db, row)
	return err
}

// Books returns every book the caller can open, with the level they hold.
func (s *Service) Books(ctx context.Context, owner string) ([]store.AddressBookAccess, error) {
	if _, err := s.EnsurePersonal(ctx, owner); err != nil {
		return nil, err
	}
	// The organization directory is a projection of the accounts in the
	// organization's domains. Populating it on read repairs organizations that
	// existed before their users did, or whose users were created before the
	// organization was assigned to the domain.
	s.ensureOrganizationDirectory(ctx, owner)
	return s.books.Accessible(ctx, s.db, owner)
}

// ensureOrganizationDirectory makes sure every enabled account in the caller's
// organization has a card in its directory. Existing cards are left alone: an
// administrator may have added a title, phone or note that the user row does
// not carry. A failure is logged and ignored: a directory that cannot be
// topped up must not stop the caller opening their personal addresses.
func (s *Service) ensureOrganizationDirectory(ctx context.Context, actor string) {
	wg, err := store.NewWorkgroups().ForAddress(ctx, s.db, actor)
	if err != nil {
		return
	}
	// The first caller may be an ordinary member. If the directory does not
	// exist yet, create it under a workgroup administrator so that reading the
	// directory does not quietly grant that member write access to it.
	owner := actor
	if members, err := store.NewWorkgroups().Members(ctx, s.db, wg.ID); err == nil {
		for _, member := range members {
			if member.IsAdmin() {
				owner = member.Address
				break
			}
		}
	}
	book, err := s.EnsureOrganization(ctx, owner, wg.ID)
	if err != nil {
		s.log.WarnContext(ctx, "could not ensure the organization directory",
			"address", actor, "workgroup", wg.ID, "error", err)
		return
	}
	existing, err := s.books.ListContacts(ctx, s.db, book.ID)
	if err != nil {
		s.log.WarnContext(ctx, "could not read the organization directory",
			"address", actor, "workgroup", wg.ID, "error", err)
		return
	}
	have := make(map[string]bool, len(existing))
	for _, card := range existing {
		have[strings.ToLower(strings.TrimSpace(card.Email))] = true
	}
	people, err := store.NewWorkgroups().People(ctx, s.db, wg.ID)
	if err != nil {
		s.log.WarnContext(ctx, "could not list the organization's people",
			"address", actor, "workgroup", wg.ID, "error", err)
		return
	}
	for _, person := range people {
		address := strings.ToLower(strings.TrimSpace(person.Address))
		if address == "" || have[address] {
			continue
		}
		if err := s.UpsertOrganizationPerson(ctx, owner, wg.ID, address, person.DisplayName, ""); err != nil {
			s.log.WarnContext(ctx, "could not add a person to the organization directory",
				"address", actor, "person", address, "error", err)
			return
		}
	}
}

// WorkgroupBooks returns the address books an organization owns.
func (s *Service) WorkgroupBooks(ctx context.Context, workgroupID int64) ([]store.AddressBook, error) {
	return s.books.ByWorkgroup(ctx, s.db, workgroupID)
}

// CreateWorkgroupBook creates a shared book owned by the organization. The
// administrator is recorded as its creator, but the workgroup owns it, so it
// survives that administrator leaving.
func (s *Service) CreateWorkgroupBook(ctx context.Context, actor string, workgroupID int64, name, description string) (store.AddressBook, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return store.AddressBook{}, fmt.Errorf("%w: a book needs a name", ErrInvalid)
	}
	if len([]rune(name)) > maxBookName {
		return store.AddressBook{}, fmt.Errorf("%w: the name is too long", ErrInvalid)
	}
	base := slugify(name)
	for attempt := 1; attempt <= 50; attempt++ {
		slug := base
		if attempt > 1 {
			slug = fmt.Sprintf("%s-%d", base, attempt)
		}
		book, err := s.books.Create(ctx, s.db, store.AddressBook{
			Owner:       strings.ToLower(strings.TrimSpace(actor)),
			WorkgroupID: &workgroupID,
			Scope:       store.AddressBookShared,
			Name:        name,
			Slug:        slug,
			Description: strings.TrimSpace(description),
		})
		if err == nil {
			return book, nil
		}
		if !errors.Is(err, store.ErrConflict) {
			return store.AddressBook{}, err
		}
	}
	return store.AddressBook{}, fmt.Errorf("%w: too many books with that name", ErrInvalid)
}

// workgroupBook loads a book and refuses anything that is not one belonging to
// the named organization. A personal book is administered by its owner, and
// letting an administrator reach it through an organization path would turn
// "share the organization's book" into a way to grant access to somebody's
// private contacts.
func (s *Service) workgroupBook(ctx context.Context, workgroupID, bookID int64) (store.AddressBook, error) {
	book, err := s.books.Get(ctx, s.db, bookID)
	if err != nil {
		return store.AddressBook{}, translate(err)
	}
	if book.WorkgroupID == nil {
		return store.AddressBook{}, fmt.Errorf("%w: that address book belongs to a person, not to an organization", ErrInvalid)
	}
	if *book.WorkgroupID != workgroupID {
		return store.AddressBook{}, ErrNotFound
	}
	return book, nil
}

// WorkgroupBookShares lists the shares on an organization book.
func (s *Service) WorkgroupBookShares(ctx context.Context, workgroupID, bookID int64) ([]store.AddressBookShare, error) {
	if _, err := s.workgroupBook(ctx, workgroupID, bookID); err != nil {
		return nil, err
	}
	return s.books.ListShares(ctx, s.db, bookID)
}

// ShareWorkgroupBook grants an organization book to a person or group. Unlike
// a personal share this is active immediately: the organization is sharing a
// book it owns, not offering an administrator's own address book.
func (s *Service) ShareWorkgroupBook(ctx context.Context, workgroupID, bookID int64, kind, address string, groupID int64, level string) (store.AddressBookShare, error) {
	if _, err := s.workgroupBook(ctx, workgroupID, bookID); err != nil {
		return store.AddressBookShare{}, err
	}
	share := store.AddressBookShare{
		BookID:      bookID,
		SubjectKind: kind,
		Level:       level,
		Status:      store.AddressBookShareActive,
	}
	switch kind {
	case store.ShareSubjectUser:
		address = strings.ToLower(strings.TrimSpace(address))
		if address == "" {
			return store.AddressBookShare{}, fmt.Errorf("%w: a share needs an address", ErrInvalid)
		}
		share.SubjectAddress = &address
	case store.ShareSubjectGroup:
		if groupID == 0 {
			return store.AddressBookShare{}, fmt.Errorf("%w: a share needs a group", ErrInvalid)
		}
		share.SubjectGroupID = &groupID
	default:
		return store.AddressBookShare{}, fmt.Errorf("%w: subject kind must be user or group", ErrInvalid)
	}
	return s.books.PutShare(ctx, s.db, share)
}

// UnshareWorkgroupBook removes a share from an organization book.
func (s *Service) UnshareWorkgroupBook(ctx context.Context, workgroupID, bookID, shareID int64) error {
	if _, err := s.workgroupBook(ctx, workgroupID, bookID); err != nil {
		return err
	}
	return translate(s.books.DeleteShare(ctx, s.db, bookID, shareID))
}

// CreateBook creates a named book owned by the caller.
func (s *Service) CreateBook(ctx context.Context, owner, name, description string) (store.AddressBook, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return store.AddressBook{}, fmt.Errorf("%w: a book needs a name", ErrInvalid)
	}
	if len([]rune(name)) > maxBookName {
		return store.AddressBook{}, fmt.Errorf("%w: the name is too long", ErrInvalid)
	}
	base := slugify(name)
	for attempt := 1; attempt <= 50; attempt++ {
		slug := base
		if attempt > 1 {
			slug = fmt.Sprintf("%s-%d", base, attempt)
		}
		book, err := s.books.Create(ctx, s.db, store.AddressBook{
			Owner:       strings.ToLower(strings.TrimSpace(owner)),
			Scope:       store.AddressBookShared,
			Name:        name,
			Slug:        slug,
			Description: strings.TrimSpace(description),
		})
		if err == nil {
			return book, nil
		}
		if !errors.Is(err, store.ErrConflict) {
			return store.AddressBook{}, err
		}
	}
	return store.AddressBook{}, fmt.Errorf("%w: too many books with that name", ErrInvalid)
}

// Book returns one book the caller may read, with their level.
func (s *Service) Book(ctx context.Context, owner string, id int64) (store.AddressBookAccess, error) {
	access, ok, err := s.require(ctx, owner, id, store.AddressBookShareRead)
	if err != nil {
		return store.AddressBookAccess{}, err
	}
	if !ok {
		return store.AddressBookAccess{}, ErrDenied
	}
	return access, nil
}

// CreateBookAt creates a named book with an explicit path segment, which is
// what a CardDAV MKCOL names. The web form uses CreateBook, which derives one.
func (s *Service) CreateBookAt(ctx context.Context, owner, name, slug, description string) (store.AddressBook, error) {
	name = strings.TrimSpace(name)
	slug = slugify(slug)
	if name == "" {
		name = slug
	}
	if slug == "" {
		return store.AddressBook{}, fmt.Errorf("%w: a book needs a path", ErrInvalid)
	}
	return s.books.Create(ctx, s.db, store.AddressBook{
		Owner:       strings.ToLower(strings.TrimSpace(owner)),
		Scope:       store.AddressBookShared,
		Name:        name,
		Slug:        slug,
		Description: strings.TrimSpace(description),
	})
}

// CardRows returns the stored cards of a book, for the CardDAV backend, which
// needs the vCard rather than the form fields.
func (s *Service) CardRows(ctx context.Context, owner string, bookID int64) ([]store.AddressContact, error) {
	if _, ok, err := s.require(ctx, owner, bookID, store.AddressBookShareRead); err != nil {
		return nil, err
	} else if !ok {
		return nil, ErrDenied
	}
	return s.books.ListContacts(ctx, s.db, bookID)
}

// UpdateBook renames a book the caller owns. The personal book may be renamed
// but not removed; a named book is the owner's to change.
func (s *Service) UpdateBook(ctx context.Context, owner string, id int64, name, description string) (store.AddressBook, error) {
	access, ok, err := s.require(ctx, owner, id, store.AddressBookShareWrite)
	if err != nil {
		return store.AddressBook{}, err
	}
	if !ok || !access.IsOwner {
		return store.AddressBook{}, ErrDenied
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return store.AddressBook{}, fmt.Errorf("%w: a book needs a name", ErrInvalid)
	}
	return s.books.Update(ctx, s.db, id, name, description)
}

// DeleteBook removes a named book. The personal book cannot be deleted.
func (s *Service) DeleteBook(ctx context.Context, owner string, id int64) error {
	access, ok, err := s.require(ctx, owner, id, store.AddressBookShareWrite)
	if err != nil {
		return err
	}
	if !ok || !access.IsOwner || access.Scope == store.AddressBookPersonal {
		return ErrDenied
	}
	return s.books.Delete(ctx, s.db, id)
}

// Cards returns every card in a book.
func (s *Service) Cards(ctx context.Context, owner string, bookID int64) ([]Entry, error) {
	if _, ok, err := s.require(ctx, owner, bookID, store.AddressBookShareRead); err != nil {
		return nil, err
	} else if !ok {
		return nil, ErrDenied
	}
	rows, err := s.books.ListContacts(ctx, s.db, bookID)
	if err != nil {
		return nil, err
	}
	out := make([]Entry, 0, len(rows))
	for _, row := range rows {
		out = append(out, toEntry(row))
	}
	return out, nil
}

// ExportVCard returns every card in a book as one vCard file, with the file
// name the download should carry. Read access is the whole requirement: a book
// the caller can open — their own, one shared with them, or their
// organization's directory — can be exported, and a book they cannot open is
// refused rather than silently emptied.
func (s *Service) ExportVCard(ctx context.Context, owner string, bookID int64) ([]byte, string, error) {
	access, ok, err := s.require(ctx, owner, bookID, store.AddressBookShareRead)
	if err != nil {
		return nil, "", err
	}
	if !ok {
		return nil, "", ErrDenied
	}
	rows, err := s.books.ListContacts(ctx, s.db, bookID)
	if err != nil {
		return nil, "", translate(err)
	}
	return encodeBookVCard(rows, access.Name)
}

// ExportWorkgroupBookVCard exports a book the organization owns. The
// administration API is the only caller, and the book must belong to the
// named workgroup, so an id from one organization cannot be read through
// another's route.
func (s *Service) ExportWorkgroupBookVCard(ctx context.Context, workgroupID, bookID int64) ([]byte, string, error) {
	book, err := s.books.Get(ctx, s.db, bookID)
	if err != nil {
		return nil, "", translate(err)
	}
	if book.WorkgroupID == nil || *book.WorkgroupID != workgroupID {
		return nil, "", ErrNotFound
	}
	rows, err := s.books.ListContacts(ctx, s.db, bookID)
	if err != nil {
		return nil, "", translate(err)
	}
	return encodeBookVCard(rows, book.Name)
}

// encodeBookVCard joins stored cards into one file. Each card is already a
// complete BEGIN/END block; the only work is making sure the lines end in CRLF
// as RFC 6350 requires and that one card cannot run into the next.
func encodeBookVCard(rows []store.AddressContact, name string) ([]byte, string, error) {
	var buf bytes.Buffer
	for _, row := range rows {
		card := strings.ReplaceAll(row.VCard, "\r\n", "\n")
		card = strings.ReplaceAll(card, "\n", "\r\n")
		if card != "" && !strings.HasSuffix(card, "\r\n") {
			card += "\r\n"
		}
		buf.WriteString(card)
	}
	slug := slugify(name)
	if slug == "" {
		slug = "address-book"
	}
	return buf.Bytes(), slug + ".vcf", nil
}

// CountCards returns how many cards a book holds.
func (s *Service) CountCards(ctx context.Context, owner string, bookID int64) (int, error) {
	if _, ok, err := s.require(ctx, owner, bookID, store.AddressBookShareRead); err != nil {
		return 0, err
	} else if !ok {
		return 0, ErrDenied
	}
	return s.books.CountContacts(ctx, s.db, bookID)
}

// GetCard returns one card.
func (s *Service) GetCard(ctx context.Context, owner string, bookID, id int64) (Entry, error) {
	if _, ok, err := s.require(ctx, owner, bookID, store.AddressBookShareRead); err != nil {
		return Entry{}, err
	} else if !ok {
		return Entry{}, ErrDenied
	}
	row, err := s.books.GetContact(ctx, s.db, bookID, id)
	if err != nil {
		return Entry{}, translate(err)
	}
	return toEntry(row), nil
}

// VCardPreview is one card read from an import file, before anything is
// written. Duplicate is true when the address book already holds the same
// address or UID, or when an earlier card in the same file does.
type VCardPreview struct {
	DisplayName string   `json:"displayName"`
	Emails      []string `json:"emails"`
	UID         string   `json:"uid,omitempty"`
	Duplicate   bool     `json:"duplicate"`
	Match       string   `json:"match,omitempty"`
}

// VCardImportResult reports what an import wrote and what it left alone.
type VCardImportResult struct {
	Imported int      `json:"imported"`
	Skipped  int      `json:"skipped"`
	Failed   int      `json:"failed"`
	Errors   []string `json:"errors,omitempty"`
}

// PreviewVCardImport parses a file and reports which cards are already
// present. It writes nothing: the preview is how an administrator sees the
// duplicates before deciding to import.
func (s *Service) PreviewVCardImport(ctx context.Context, owner string, bookID int64, data []byte) ([]VCardPreview, error) {
	if _, ok, err := s.require(ctx, owner, bookID, store.AddressBookShareWrite); err != nil {
		return nil, err
	} else if !ok {
		return nil, ErrDenied
	}
	cards, err := parseVCards(data)
	if err != nil {
		return nil, err
	}
	rows, err := s.books.ListContacts(ctx, s.db, bookID)
	if err != nil {
		return nil, err
	}
	byEmail, byUID := existingCardKeys(rows)
	seenEmail, seenUID := map[string]bool{}, map[string]bool{}
	out := make([]VCardPreview, 0, len(cards))
	for _, card := range cards {
		row, err := importRow(bookID, card)
		if err != nil {
			return nil, err
		}
		preview := VCardPreview{
			DisplayName: row.DisplayName,
			Emails:      card.Values(vcard.FieldEmail),
			UID:         row.UID,
		}
		if match := duplicateReason(row, byEmail, byUID, seenEmail, seenUID); match != "" {
			preview.Duplicate = true
			preview.Match = match
		}
		seenEmail[strings.ToLower(strings.TrimSpace(row.Email))] = true
		seenUID[row.UID] = true
		out = append(out, preview)
	}
	return out, nil
}

// ImportVCards writes every card that is not already in the book. A duplicate
// is skipped rather than updated: an import is a bulk add, and silently
// replacing a carefully edited existing card is not what "import" promises.
func (s *Service) ImportVCards(ctx context.Context, owner string, bookID int64, data []byte) (VCardImportResult, error) {
	if _, ok, err := s.require(ctx, owner, bookID, store.AddressBookShareWrite); err != nil {
		return VCardImportResult{}, err
	} else if !ok {
		return VCardImportResult{}, ErrDenied
	}
	cards, err := parseVCards(data)
	if err != nil {
		return VCardImportResult{}, err
	}
	rows, err := s.books.ListContacts(ctx, s.db, bookID)
	if err != nil {
		return VCardImportResult{}, err
	}
	byEmail, byUID := existingCardKeys(rows)
	seenEmail, seenUID := map[string]bool{}, map[string]bool{}
	var out VCardImportResult
	for _, card := range cards {
		row, err := importRow(bookID, card)
		if err != nil {
			out.Failed++
			out.Errors = append(out.Errors, err.Error())
			continue
		}
		if duplicateReason(row, byEmail, byUID, seenEmail, seenUID) != "" {
			out.Skipped++
			continue
		}
		if _, err := s.books.CreateContact(ctx, s.db, row); err != nil {
			out.Failed++
			out.Errors = append(out.Errors, fmt.Sprintf("%s: %v", row.DisplayName, err))
			continue
		}
		out.Imported++
		seenEmail[strings.ToLower(strings.TrimSpace(row.Email))] = true
		seenUID[row.UID] = true
	}
	return out, nil
}

func parseVCards(data []byte) ([]vcard.Card, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, fmt.Errorf("%w: the file is empty", ErrInvalid)
	}
	dec := vcard.NewDecoder(bytes.NewReader(data))
	var cards []vcard.Card
	for {
		card, err := dec.Decode()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("%w: the file is not a valid vCard", ErrInvalid)
		}
		if card != nil {
			cards = append(cards, card)
		}
		if len(cards) > 5000 {
			return nil, fmt.Errorf("%w: the file holds too many contacts", ErrInvalid)
		}
	}
	if len(cards) == 0 {
		return nil, fmt.Errorf("%w: the file holds no contacts", ErrInvalid)
	}
	return cards, nil
}

func importRow(bookID int64, card vcard.Card) (store.AddressContact, error) {
	if strings.TrimSpace(card.Value(vcard.FieldUID)) == "" {
		card.SetValue(vcard.FieldUID, newUID())
	}
	row, err := rowFromCard(bookID, card)
	if err != nil {
		return store.AddressContact{}, err
	}
	if len(row.VCard) > maxCardSize {
		return store.AddressContact{}, fmt.Errorf("%w: the card is too large", ErrInvalid)
	}
	return row, nil
}

func existingCardKeys(rows []store.AddressContact) (map[string]string, map[string]string) {
	byEmail := make(map[string]string, len(rows))
	byUID := make(map[string]string, len(rows))
	for _, row := range rows {
		if email := strings.ToLower(strings.TrimSpace(row.Email)); email != "" {
			byEmail[email] = row.DisplayName
		}
		if row.UID != "" {
			byUID[row.UID] = row.DisplayName
		}
	}
	return byEmail, byUID
}

func duplicateReason(row store.AddressContact, byEmail, byUID map[string]string, seenEmail, seenUID map[string]bool) string {
	email := strings.ToLower(strings.TrimSpace(row.Email))
	if email != "" {
		if name, ok := byEmail[email]; ok {
			return "already in this book" + nameSuffix(name)
		}
		if seenEmail[email] {
			return "duplicate in this file"
		}
	}
	if row.UID != "" {
		if name, ok := byUID[row.UID]; ok {
			return "already in this book" + nameSuffix(name)
		}
		if seenUID[row.UID] {
			return "duplicate in this file"
		}
	}
	return ""
}

func nameSuffix(name string) string {
	if strings.TrimSpace(name) == "" {
		return ""
	}
	return " (" + name + ")"
}

// CreateCard adds a card to a book the caller may write.
func (s *Service) CreateCard(ctx context.Context, owner string, bookID int64, in Input) (Entry, error) {
	if _, ok, err := s.require(ctx, owner, bookID, store.AddressBookShareWrite); err != nil {
		return Entry{}, err
	} else if !ok {
		return Entry{}, ErrDenied
	}
	card, err := buildCard(in, newUID())
	if err != nil {
		return Entry{}, err
	}
	row, err := rowFromCard(bookID, card)
	if err != nil {
		return Entry{}, err
	}
	created, err := s.books.CreateContact(ctx, s.db, row)
	if err != nil {
		return Entry{}, translate(err)
	}
	return toEntry(created), nil
}

// UpdateCard replaces a card's contents, keeping its UID.
func (s *Service) UpdateCard(ctx context.Context, owner string, bookID, id int64, in Input) (Entry, error) {
	if _, ok, err := s.require(ctx, owner, bookID, store.AddressBookShareWrite); err != nil {
		return Entry{}, err
	} else if !ok {
		return Entry{}, ErrDenied
	}
	existing, err := s.books.GetContact(ctx, s.db, bookID, id)
	if err != nil {
		return Entry{}, translate(err)
	}
	card, err := buildCard(in, existing.UID)
	if err != nil {
		return Entry{}, err
	}
	row, err := rowFromCard(bookID, card)
	if err != nil {
		return Entry{}, err
	}
	row.ID = id
	updated, err := s.books.UpdateContact(ctx, s.db, row)
	if err != nil {
		return Entry{}, translate(err)
	}
	return toEntry(updated), nil
}

// UpdateCardPreserving replaces the fields the forms edit while leaving every
// other vCard property alone. A card that came from a phone or another
// CardDAV client can carry fields this server does not model (a photo,
// categories, X- properties); editing it from Outlook must not discard them.
func (s *Service) UpdateCardPreserving(ctx context.Context, owner string, bookID, id int64, in Input) (Entry, error) {
	if _, ok, err := s.require(ctx, owner, bookID, store.AddressBookShareWrite); err != nil {
		return Entry{}, err
	} else if !ok {
		return Entry{}, ErrDenied
	}
	existing, err := s.books.GetContact(ctx, s.db, bookID, id)
	if err != nil {
		return Entry{}, translate(err)
	}
	card, err := decodeCard(existing.VCard)
	if err != nil {
		return Entry{}, err
	}
	if err := applyInput(card, in); err != nil {
		return Entry{}, err
	}
	if len(encodeCard(card)) > maxCardSize {
		return Entry{}, fmt.Errorf("%w: the card is too large", ErrInvalid)
	}
	row, err := rowFromCard(bookID, card)
	if err != nil {
		return Entry{}, err
	}
	row.ID = id
	updated, err := s.books.UpdateContact(ctx, s.db, row)
	if err != nil {
		return Entry{}, translate(err)
	}
	return toEntry(updated), nil
}

// DeleteCard removes a card.
func (s *Service) DeleteCard(ctx context.Context, owner string, bookID, id int64) error {
	if _, ok, err := s.require(ctx, owner, bookID, store.AddressBookShareWrite); err != nil {
		return err
	} else if !ok {
		return ErrDenied
	}
	return translate(s.books.DeleteContact(ctx, s.db, bookID, id))
}

// PutCard stores a card that arrived over CardDAV. The UID in the card is the
// identity; an empty one is generated, which is what a client that only sent a
// path expects.
func (s *Service) PutCard(ctx context.Context, owner string, bookID int64, uid string, card vcard.Card) (Entry, error) {
	if _, ok, err := s.require(ctx, owner, bookID, store.AddressBookShareWrite); err != nil {
		return Entry{}, err
	} else if !ok {
		return Entry{}, ErrDenied
	}
	if uid == "" {
		uid = card.Value(vcard.FieldUID)
	}
	if uid == "" {
		uid = newUID()
	}
	card.SetValue(vcard.FieldUID, uid)
	row, err := rowFromCard(bookID, card)
	if err != nil {
		return Entry{}, err
	}
	existing, err := s.books.GetContactByUID(ctx, s.db, bookID, uid)
	if err == nil {
		row.ID = existing.ID
		updated, err := s.books.UpdateContact(ctx, s.db, row)
		if err != nil {
			return Entry{}, translate(err)
		}
		return toEntry(updated), nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return Entry{}, err
	}
	created, err := s.books.CreateContact(ctx, s.db, row)
	if err != nil {
		return Entry{}, translate(err)
	}
	return toEntry(created), nil
}

// GetCardByUID returns a card by its vCard UID, for CardDAV.
func (s *Service) GetCardByUID(ctx context.Context, owner string, bookID int64, uid string) (store.AddressContact, error) {
	if _, ok, err := s.require(ctx, owner, bookID, store.AddressBookShareRead); err != nil {
		return store.AddressContact{}, err
	} else if !ok {
		return store.AddressContact{}, ErrDenied
	}
	row, err := s.books.GetContactByUID(ctx, s.db, bookID, uid)
	if err != nil {
		return store.AddressContact{}, translate(err)
	}
	return row, nil
}

// DeleteCardByUID removes a card by its vCard UID, for CardDAV.
func (s *Service) DeleteCardByUID(ctx context.Context, owner string, bookID int64, uid string) error {
	if _, ok, err := s.require(ctx, owner, bookID, store.AddressBookShareWrite); err != nil {
		return err
	} else if !ok {
		return ErrDenied
	}
	row, err := s.books.GetContactByUID(ctx, s.db, bookID, uid)
	if err != nil {
		return translate(err)
	}
	return translate(s.books.DeleteContact(ctx, s.db, bookID, row.ID))
}

// DirectoryEntry is one person as the GAL shows them: the fields Outlook's
// address book displays beside a name.
type DirectoryEntry struct {
	Address       string
	Name          string
	Title         string
	Company       string
	Department    string
	BusinessPhone string
	MobilePhone   string
	PrimaryPhone  string
}

// DirectoryEntries returns the organization directory as the MAPI address book
// needs it: everyone in an organization book, with the card fields that fit the
// GAL columns.
//
// It reads the cards rather than the user rows, because the directory is where
// an administrator puts a person's title and phone; a user row has no such
// fields to read.
func (s *Service) DirectoryEntries(ctx context.Context) ([]DirectoryEntry, error) {
	var rows []store.AddressContact
	err := s.db.SelectContext(ctx, &rows, `
		SELECT c.*
		FROM contacts c
		JOIN address_books b ON b.id = c.book_id
		WHERE b.scope = 'organization'
		ORDER BY c.display_name, c.email`)
	if err != nil {
		return nil, fmt.Errorf("contacts: listing the organization directory: %w", err)
	}

	out := make([]DirectoryEntry, 0, len(rows))
	seen := make(map[string]bool, len(rows))
	for _, row := range rows {
		address := strings.ToLower(strings.TrimSpace(row.Email))
		if address == "" || seen[address] {
			continue
		}
		seen[address] = true
		entry := toEntry(row)
		name := strings.TrimSpace(entry.DisplayName)
		if name == "" {
			name = address
		}
		item := DirectoryEntry{
			Address:    address,
			Name:       name,
			Title:      entry.Title,
			Company:    entry.Organization,
			Department: entry.Department,
		}
		for _, phone := range entry.Phones {
			if item.PrimaryPhone == "" {
				item.PrimaryPhone = phone.Value
			}
			switch strings.ToLower(phone.Type) {
			case "cell", "mobile":
				if item.MobilePhone == "" {
					item.MobilePhone = phone.Value
				}
			case "work", "voice":
				if item.BusinessPhone == "" {
					item.BusinessPhone = phone.Value
				}
			}
		}
		out = append(out, item)
	}
	return out, nil
}

// Search returns autocomplete candidates from every book the caller can read.
//
// The same address can appear in several books; the personal one wins, because
// the user wrote that card and it is the name they expect to see. The source is
// carried through so a meeting or a message can show which book a suggestion
// came from.
func (s *Service) Search(ctx context.Context, owner, query string, limit int) ([]Suggestion, error) {
	books, err := s.Books(ctx, owner)
	if err != nil {
		return nil, err
	}
	if len(books) == 0 {
		return nil, nil
	}
	index := make(map[int64]store.AddressBookAccess, len(books))
	ids := make([]int64, 0, len(books))
	for _, book := range books {
		index[book.ID] = book
		ids = append(ids, book.ID)
	}
	if limit <= 0 || limit > 100 {
		limit = 25
	}
	rows, err := s.books.Search(ctx, s.db, ids, query, limit*4)
	if err != nil {
		return nil, err
	}

	best := make(map[string]Suggestion)
	for _, row := range rows {
		book := index[row.BookID]
		entry := toEntry(row)
		for _, email := range entry.Emails {
			address := strings.ToLower(strings.TrimSpace(email.Value))
			if address == "" {
				continue
			}
			candidate := Suggestion{
				Address:     address,
				DisplayName: entry.DisplayName,
				Source:      book.Name,
				Scope:       book.Scope,
				BookID:      book.ID,
			}
			current, ok := best[address]
			if !ok || scopePriority(candidate.Scope) < scopePriority(current.Scope) {
				best[address] = candidate
			}
		}
	}

	out := make([]Suggestion, 0, len(best))
	for _, candidate := range best {
		out = append(out, candidate)
	}
	sort.Slice(out, func(i, j int) bool {
		left := strings.ToLower(out[i].DisplayName + "\x00" + out[i].Address)
		right := strings.ToLower(out[j].DisplayName + "\x00" + out[j].Address)
		return left < right
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// Suggest is the composer's autocomplete: the address books merged with the
// caller's mail-history cache.
//
// A card wins over the cache for the same address — the name and the book are
// what the user wrote, and the cache only ever carries what a header carried.
// The ordering is the one the composer asks for: the addresses used most in
// Sent first, then total usage, then the most recent, then alphabetically —
// cards included, so a correspondent the user writes to daily outranks a
// directory entry nobody has written to.
//
// Both halves are scoped to the caller: the books through the same access
// rules Search applies, and the cache by its owner column, so neither half can
// surface an address the caller has no business seeing.
func (s *Service) Suggest(ctx context.Context, owner, query string, limit int) ([]Suggestion, error) {
	if strings.TrimSpace(query) == "" {
		return nil, nil
	}
	if limit <= 0 || limit > 50 {
		limit = 15
	}
	owner = strings.ToLower(strings.TrimSpace(owner))

	cardHits, err := s.Search(ctx, owner, query, limit*2)
	if err != nil {
		return nil, err
	}
	cacheHits, err := s.addresses.Suggest(ctx, s.db, owner, query, limit*2)
	if err != nil {
		return nil, err
	}

	type ranked struct {
		sug   Suggestion
		sent  int
		total int
		last  time.Time
	}
	byAddress := make(map[string]*ranked, len(cardHits)+len(cacheHits))
	for _, hit := range cacheHits {
		address := strings.ToLower(hit.Address)
		byAddress[address] = &ranked{
			sug:   Suggestion{Address: address, DisplayName: hit.DisplayName, Source: "mail"},
			sent:  hit.SentCount,
			total: hit.TotalCount,
			last:  hit.LastUsedAt,
		}
	}
	for _, hit := range cardHits {
		entry, ok := byAddress[hit.Address]
		if !ok {
			entry = &ranked{sug: hit}
			byAddress[hit.Address] = entry
		}
		// The card replaces the cached suggestion for the address: its name
		// and its book are the ones the user chose.
		entry.sug = hit
	}

	// The cards may be addresses the cache never saw ranked for — and the
	// cache's figures are what order the whole list by — so read the counters
	// for every address in the merge in one go. A missing row is zero usage.
	if len(byAddress) > 0 {
		addresses := make([]string, 0, len(byAddress))
		for address := range byAddress {
			addresses = append(addresses, address)
		}
		counters, err := s.addresses.Counters(ctx, s.db, owner, addresses)
		if err != nil {
			// The merge still works without the figures; it just ranks the
			// cards alphabetically. A warning, never a failed suggestion.
			s.log.Warn("contacts: could not read usage counters for suggestions", "owner", owner, "error", err)
		} else {
			for address, entry := range byAddress {
				if counter, ok := counters[address]; ok {
					entry.sent, entry.total, entry.last = counter.SentCount, counter.TotalCount, counter.LastUsedAt
				}
			}
		}
	}

	out := make([]ranked, 0, len(byAddress))
	for _, entry := range byAddress {
		out = append(out, *entry)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].sent != out[j].sent {
			return out[i].sent > out[j].sent
		}
		if out[i].total != out[j].total {
			return out[i].total > out[j].total
		}
		if !out[i].last.Equal(out[j].last) {
			return out[i].last.After(out[j].last)
		}
		left := strings.ToLower(out[i].sug.DisplayName + "\x00" + out[i].sug.Address)
		right := strings.ToLower(out[j].sug.DisplayName + "\x00" + out[j].sug.Address)
		return left < right
	})
	if len(out) > limit {
		out = out[:limit]
	}
	suggestions := make([]Suggestion, len(out))
	for i, entry := range out {
		suggestions[i] = entry.sug
	}
	return suggestions, nil
}

// KnownByAddress finds the card an address already has, among the books the
// owner can read, the personal book first. It is what the composer's context
// menu asks before offering "add to contacts": an address that is already a
// card is shown, not added again.
//
// The second result is false when no readable book holds the address, which
// is not an error — the caller decides what "unknown" means.
func (s *Service) KnownByAddress(ctx context.Context, owner, address string) (Entry, bool, error) {
	address = strings.ToLower(strings.TrimSpace(address))
	if address == "" {
		return Entry{}, false, nil
	}
	books, err := s.Books(ctx, owner)
	if err != nil {
		return Entry{}, false, err
	}
	sort.SliceStable(books, func(i, j int) bool {
		return scopePriority(books[i].Scope) < scopePriority(books[j].Scope)
	})
	for _, book := range books {
		row, err := s.books.FindContactByEmail(ctx, s.db, book.ID, address)
		if err == nil {
			return toEntry(row), true, nil
		}
		if !errors.Is(err, store.ErrNotFound) {
			// One book that cannot be read must not hide the others; the
			// loop continues and only a real failure on every book surfaces.
			s.log.Warn("contacts: could not look an address up in a book",
				"book", book.ID, "address", address, "error", err)
		}
	}
	return Entry{}, false, nil
}

// AddRecipients adds the addresses a message was sent to to the sender's
// personal book. It never replaces an existing card: the user's own card, with
// whatever they wrote on it, is not improved by a name that arrived in a To
// header.
func (s *Service) AddRecipients(ctx context.Context, owner string, recipients []Recipient) {
	personal, err := s.EnsurePersonal(ctx, owner)
	if err != nil {
		s.log.Warn("contacts: could not open the personal book", "owner", owner, "error", err)
		return
	}
	owner = strings.ToLower(strings.TrimSpace(owner))
	for _, recipient := range recipients {
		address := strings.ToLower(strings.TrimSpace(recipient.Address))
		if address == "" || address == owner {
			continue
		}
		if _, err := s.books.FindContactByEmail(ctx, s.db, personal.ID, address); err == nil {
			continue
		} else if !errors.Is(err, store.ErrNotFound) {
			s.log.Warn("contacts: could not look up a recipient", "address", address, "error", err)
			continue
		}
		_, err := s.CreateCard(ctx, owner, personal.ID, Input{
			DisplayName: strings.TrimSpace(recipient.Name),
			Emails:      []Email{{Type: "work", Value: address}},
		})
		if err != nil {
			s.log.Warn("contacts: could not add a recipient", "address", address, "error", err)
			continue
		}
		// The card's FN has to be something a CardDAV client can display, so
		// it is the address for now. The projection stays empty: the address
		// is not a name, and the first non-junk message from this person is
		// what fills it in.
		if strings.TrimSpace(recipient.Name) == "" {
			row, err := s.books.FindContactByEmail(ctx, s.db, personal.ID, address)
			if err == nil && row.DisplayName != "" {
				row.DisplayName = ""
				if _, err := s.books.UpdateContact(ctx, s.db, row); err != nil {
					s.log.Warn("contacts: could not clear an unnamed card's name", "address", address, "error", err)
				}
			}
		}
	}
}

// UpdateNameFromInbound fills in a contact's name when the sender wrote to us
// with a display name and the card has none yet.
//
// It updates only a card that already exists: receiving mail from a stranger is
// not an instruction to put them in the address book, but it is the best answer
// available to "who is this?" for somebody already there.
func (s *Service) UpdateNameFromInbound(ctx context.Context, owner, fromAddress, fromName string) {
	fromName = strings.TrimSpace(fromName)
	if fromName == "" {
		return
	}
	personal, err := s.EnsurePersonal(ctx, owner)
	if err != nil {
		return
	}
	row, err := s.books.FindContactByEmail(ctx, s.db, personal.ID, fromAddress)
	if err != nil {
		// No card, or the lookup failed: either way there is nothing to update.
		return
	}
	if strings.TrimSpace(row.DisplayName) != "" {
		return
	}
	card, err := decodeCard(row.VCard)
	if err != nil {
		return
	}
	card.SetValue(vcard.FieldFormattedName, fromName)
	updated, err := rowFromCard(personal.ID, card)
	if err != nil {
		return
	}
	updated.ID = row.ID
	if _, err := s.books.UpdateContact(ctx, s.db, updated); err != nil {
		s.log.Warn("contacts: could not update a contact name", "address", fromAddress, "error", err)
	}
}

// Shares returns the shares on a book the caller owns.
func (s *Service) Shares(ctx context.Context, owner string, bookID int64) ([]store.AddressBookShare, error) {
	access, ok, err := s.require(ctx, owner, bookID, store.AddressBookShareWrite)
	if err != nil {
		return nil, err
	}
	if !ok || !access.IsOwner {
		return nil, ErrDenied
	}
	return s.books.ListShares(ctx, s.db, bookID)
}

// Share offers a book to a person or a group. The share starts pending; the
// caller sends the notification, because only the HTTP layer knows the sender's
// display name and the mail service.
func (s *Service) Share(ctx context.Context, owner string, bookID int64, kind, address string, groupID int64, level string) (store.AddressBookShare, error) {
	access, ok, err := s.require(ctx, owner, bookID, store.AddressBookShareWrite)
	if err != nil {
		return store.AddressBookShare{}, err
	}
	if !ok || !access.IsOwner || access.Scope != store.AddressBookShared {
		return store.AddressBookShare{}, ErrDenied
	}
	share := store.AddressBookShare{
		BookID:      bookID,
		SubjectKind: kind,
		Level:       level,
		Status:      store.AddressBookSharePending,
	}
	switch kind {
	case store.ShareSubjectUser:
		address = strings.ToLower(strings.TrimSpace(address))
		if address == "" {
			return store.AddressBookShare{}, fmt.Errorf("%w: a share needs an address", ErrInvalid)
		}
		if address == strings.ToLower(strings.TrimSpace(owner)) {
			return store.AddressBookShare{}, fmt.Errorf("%w: the owner already has the book", ErrInvalid)
		}
		share.SubjectAddress = &address
	case store.ShareSubjectGroup:
		if groupID == 0 {
			return store.AddressBookShare{}, fmt.Errorf("%w: a share needs a group", ErrInvalid)
		}
		share.SubjectGroupID = &groupID
	default:
		return store.AddressBookShare{}, fmt.Errorf("%w: subject kind must be user or group", ErrInvalid)
	}
	return s.books.PutShare(ctx, s.db, share)
}

// Unshare removes a share by id.
func (s *Service) Unshare(ctx context.Context, owner string, bookID, shareID int64) error {
	access, ok, err := s.require(ctx, owner, bookID, store.AddressBookShareWrite)
	if err != nil {
		return err
	}
	if !ok || !access.IsOwner {
		return ErrDenied
	}
	return translate(s.books.DeleteShare(ctx, s.db, bookID, shareID))
}

// Offers returns books waiting for the caller to answer.
func (s *Service) Offers(ctx context.Context, owner string) ([]store.AddressBookShareOffer, error) {
	return s.books.Offers(ctx, s.db, owner)
}

// Decide answers an offer.
func (s *Service) Decide(ctx context.Context, owner string, shareID int64, decision string) (store.AddressBookShare, error) {
	share, err := s.books.Decide(ctx, s.db, shareID, owner, decision)
	return share, translate(err)
}

// require resolves the caller's access and whether it meets the wanted level.
func (s *Service) require(ctx context.Context, owner string, bookID int64, want string) (store.AddressBookAccess, bool, error) {
	access, ok, err := s.books.Access(ctx, s.db, bookID, owner)
	if err != nil {
		return access, false, translate(err)
	}
	if !ok {
		return access, false, nil
	}
	if want == store.AddressBookShareWrite && access.Level != store.AddressBookShareWrite {
		return access, false, nil
	}
	return access, true, nil
}

func scopePriority(scope string) int {
	switch scope {
	case store.AddressBookPersonal:
		return 0
	case store.AddressBookShared:
		return 1
	default:
		return 2
	}
}

func translate(err error) error {
	switch {
	case errors.Is(err, store.ErrNotFound):
		return ErrNotFound
	case errors.Is(err, store.ErrConflict):
		return ErrInvalid
	default:
		return err
	}
}

// --- vCard ---------------------------------------------------------------

// buildCard turns the web form's fields into a vCard 3.0, the version every
// CardDAV client in use understands.
func buildCard(in Input, uid string) (vcard.Card, error) {
	card := vcard.Card{}
	card.SetValue(vcard.FieldVersion, "3.0")
	card.SetValue(vcard.FieldUID, uid)
	if err := applyInput(card, in); err != nil {
		return nil, err
	}
	if len(encodeCard(card)) > maxCardSize {
		return nil, fmt.Errorf("%w: the card is too large", ErrInvalid)
	}
	return card, nil
}

// applyInput writes the fields the web form owns onto a card. The fields the
// form does not model stay exactly as they were, which is what makes
// UpdateCardPreserving safe for a card another client wrote.
func applyInput(card vcard.Card, in Input) error {
	name := strings.TrimSpace(in.DisplayName)
	if name == "" {
		name = strings.TrimSpace(in.FirstName + " " + in.LastName)
	}
	if name == "" {
		for _, email := range in.Emails {
			if strings.TrimSpace(email.Value) != "" {
				name = strings.TrimSpace(email.Value)
				break
			}
		}
	}
	if name == "" {
		return fmt.Errorf("%w: a card needs a name or an address", ErrInvalid)
	}
	card.SetValue(vcard.FieldFormattedName, name)

	if in.FirstName != "" || in.LastName != "" {
		card.Set(vcard.FieldName, &vcard.Field{Value: strings.Join([]string{
			strings.TrimSpace(in.LastName), strings.TrimSpace(in.FirstName), "", "", "",
		}, ";")})
	} else {
		delete(card, vcard.FieldName)
	}

	delete(card, vcard.FieldEmail)
	for _, email := range in.Emails {
		value := strings.TrimSpace(email.Value)
		if value == "" {
			continue
		}
		card.Add(vcard.FieldEmail, &vcard.Field{
			Value:  value,
			Params: vcard.Params{vcard.ParamType: []string{typeOr(email.Type, vcard.TypeWork)}},
		})
	}
	delete(card, vcard.FieldTelephone)
	for _, phone := range in.Phones {
		value := strings.TrimSpace(phone.Value)
		if value == "" {
			continue
		}
		card.Add(vcard.FieldTelephone, &vcard.Field{
			Value:  value,
			Params: vcard.Params{vcard.ParamType: []string{typeOr(phone.Type, vcard.TypeVoice)}},
		})
	}
	delete(card, vcard.FieldAddress)
	for _, postal := range in.Addresses {
		if strings.TrimSpace(postal.Street+postal.City+postal.Region+postal.PostalCode+postal.Country) == "" {
			continue
		}
		card.Add(vcard.FieldAddress, &vcard.Field{
			Value: strings.Join([]string{
				"", "", postal.Street, postal.City, postal.Region, postal.PostalCode, postal.Country,
			}, ";"),
			Params: vcard.Params{vcard.ParamType: []string{typeOr(postal.Type, vcard.TypeWork)}},
		})
	}
	if in.Organization != "" || in.Department != "" {
		card.SetValue(vcard.FieldOrganization, strings.Join([]string{in.Organization, in.Department}, ";"))
	} else {
		delete(card, vcard.FieldOrganization)
	}
	if in.Title != "" {
		card.SetValue(vcard.FieldTitle, in.Title)
	} else {
		delete(card, vcard.FieldTitle)
	}
	if in.Website != "" {
		card.SetValue(vcard.FieldURL, in.Website)
	} else {
		delete(card, vcard.FieldURL)
	}
	if in.Notes != "" {
		card.SetValue(vcard.FieldNote, in.Notes)
	} else {
		delete(card, vcard.FieldNote)
	}
	if in.Birthday != "" {
		card.SetValue(vcard.FieldBirthday, in.Birthday)
	} else {
		delete(card, vcard.FieldBirthday)
	}
	return nil
}

func decodeCard(raw string) (vcard.Card, error) {
	card, err := vcard.NewDecoder(strings.NewReader(raw)).Decode()
	if err != nil {
		return nil, fmt.Errorf("%w: the card is not a vCard", ErrInvalid)
	}
	if card == nil {
		return nil, fmt.Errorf("%w: the card is empty", ErrInvalid)
	}
	return card, nil
}

func encodeCard(card vcard.Card) string {
	var buf bytes.Buffer
	if err := vcard.NewEncoder(&buf).Encode(card); err != nil {
		return ""
	}
	return buf.String()
}

// rowFromCard produces the stored row and its searchable projection.
func rowFromCard(bookID int64, card vcard.Card) (store.AddressContact, error) {
	if card.Value(vcard.FieldVersion) == "" {
		card.SetValue(vcard.FieldVersion, "3.0")
	}
	raw := encodeCard(card)
	if raw == "" {
		return store.AddressContact{}, fmt.Errorf("%w: the card could not be encoded", ErrInvalid)
	}
	display := strings.TrimSpace(card.PreferredValue(vcard.FieldFormattedName))
	if display == "" {
		display = strings.TrimSpace(card.PreferredValue(vcard.FieldEmail))
	}
	emails := card.Values(vcard.FieldEmail)
	phones := card.Values(vcard.FieldTelephone)
	organization := strings.Join(strings.Split(card.Value(vcard.FieldOrganization), ";"), " ")
	title := card.Value(vcard.FieldTitle)
	notes := card.Value(vcard.FieldNote)
	primary := ""
	if len(emails) > 0 {
		primary = strings.TrimSpace(emails[0])
	}
	// The structured name goes into the projection as well: a card imported
	// from a vCard can carry its name only as N components, with no formatted
	// name at all, and the composer has to find it by first or last name just
	// as it finds a card the web form wrote.
	searchParts := []string{display, organization, title}
	if n := card.Name(); n != nil {
		searchParts = append(searchParts, n.GivenName, n.FamilyName, n.AdditionalName,
			n.HonorificPrefix, n.HonorificSuffix)
	}
	searchParts = append(searchParts, emails...)
	searchParts = append(searchParts, phones...)
	search := strings.ToLower(strings.Join(searchParts, "\n"))

	return store.AddressContact{
		BookID:       bookID,
		UID:          card.Value(vcard.FieldUID),
		VCard:        raw,
		DisplayName:  display,
		Email:        primary,
		SearchText:   search,
		Organization: strings.TrimSpace(organization),
		Title:        strings.TrimSpace(title),
		Notes:        strings.TrimSpace(notes),
	}, nil
}

// toEntry turns a stored row back into the form the web client edits.
func toEntry(row store.AddressContact) Entry {
	out := Entry{
		ID:           row.ID,
		BookID:       row.BookID,
		UID:          row.UID,
		DisplayName:  row.DisplayName,
		Organization: row.Organization,
		Title:        row.Title,
		Notes:        row.Notes,
		VCard:        row.VCard,
		CreatedAt:    row.CreatedAt,
		UpdatedAt:    row.UpdatedAt,
	}
	card, err := decodeCard(row.VCard)
	if err != nil {
		return out
	}
	if name := card.Get(vcard.FieldName); name != nil {
		parts := strings.Split(name.Value, ";")
		if len(parts) > 0 {
			out.LastName = parts[0]
		}
		if len(parts) > 1 {
			out.FirstName = parts[1]
		}
	}
	for _, field := range card[vcard.FieldEmail] {
		out.Emails = append(out.Emails, Email{Type: firstType(field), Value: field.Value})
	}
	for _, field := range card[vcard.FieldTelephone] {
		out.Phones = append(out.Phones, Phone{Type: firstType(field), Value: field.Value})
	}
	if organization := card.Value(vcard.FieldOrganization); organization != "" {
		parts := strings.Split(organization, ";")
		out.Organization = parts[0]
		if len(parts) > 1 {
			out.Department = parts[1]
		}
	}
	for _, field := range card[vcard.FieldAddress] {
		parts := strings.Split(field.Value, ";")
		postal := Postal{Type: firstType(field)}
		if len(parts) > 2 {
			postal.Street = parts[2]
		}
		if len(parts) > 3 {
			postal.City = parts[3]
		}
		if len(parts) > 4 {
			postal.Region = parts[4]
		}
		if len(parts) > 5 {
			postal.PostalCode = parts[5]
		}
		if len(parts) > 6 {
			postal.Country = parts[6]
		}
		out.Addresses = append(out.Addresses, postal)
	}
	out.Website = card.Value(vcard.FieldURL)
	out.Birthday = card.Value(vcard.FieldBirthday)
	return out
}

func firstType(field *vcard.Field) string {
	if field == nil {
		return ""
	}
	if types := field.Params.Types(); len(types) > 0 {
		return types[0]
	}
	return ""
}

func typeOr(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}

func newUID() string {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		panic("contacts: cannot read randomness: " + err.Error())
	}
	return fmt.Sprintf("%x", buf)
}

// slugify turns a book name into the path segment a CardDAV client uses.
func slugify(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(name) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			dash = false
		default:
			if !dash && b.Len() > 0 {
				b.WriteByte('-')
				dash = true
			}
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		out = "book"
	}
	if len(out) > 60 {
		out = strings.Trim(out[:60], "-")
	}
	return out
}
