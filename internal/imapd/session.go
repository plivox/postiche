package imapd

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/plivox/postiche/internal/store"
	"github.com/rs/zerolog/log"
)

const delim = '/'

// How often IDLE looks for changes in the selected mailbox.
const idleInterval = time.Second

var systemFlags = []imap.Flag{
	imap.FlagSeen,
	imap.FlagAnswered,
	imap.FlagFlagged,
	imap.FlagDeleted,
	imap.FlagDraft,
}

var _ imapserver.SessionIMAP4rev2 = (*session)(nil)

type session struct {
	store   *store.Store
	remote  string
	account *store.Account // nil until logged in
	view    *view          // nil until a mailbox is selected
}

func ctx() context.Context {
	return context.Background()
}

// imapError turns a store error into a NO response.
func imapError(err error) error {
	if err == nil {
		return nil
	}

	e := &imap.Error{Type: imap.StatusResponseTypeNo, Text: err.Error()}

	switch {
	case errors.Is(err, store.ErrNotFound):
		e.Code = imap.ResponseCodeNonExistent
	case errors.Is(err, store.ErrExists):
		e.Code = imap.ResponseCodeAlreadyExists
	}

	return e
}

func (s *session) Close() error {
	return nil
}

func (s *session) Login(username, password string) error {
	account, err := s.store.Authenticate(ctx(), username, password)
	if err != nil {
		log.Warn().
			Str("server", "imap").
			Str("remote", s.remote).
			Str("username", username).
			Msg("login failed")

		return imapserver.ErrAuthFailed
	}

	s.account = account

	log.Info().
		Str("server", "imap").
		Str("remote", s.remote).
		Str("username", account.Address).
		Msg("login")

	return nil
}

func (s *session) mailbox(name string) (*store.Mailbox, error) {
	mb, err := s.store.Mailbox(ctx(), s.account.ID, name)

	return mb, imapError(err)
}

func (s *session) Select(
	name string,
	options *imap.SelectOptions,
) (*imap.SelectData, error) {
	mb, err := s.mailbox(name)
	if err != nil {
		return nil, err
	}

	entries, err := s.store.Entries(ctx(), mb.ID)
	if err != nil {
		return nil, err
	}

	v := &view{
		store:    s.store,
		mailbox:  mb,
		readOnly: options.ReadOnly,
	}

	var firstUnseen uint32

	for i, e := range entries {
		v.entries = append(v.entries, viewEntry{
			uid:   imap.UID(e.UID),
			flags: e.Flags,
		})

		if firstUnseen == 0 && !e.HasFlag(store.FlagSeen) {
			firstUnseen = uint32(i) + 1
		}
	}

	s.view = v

	return &imap.SelectData{
		Flags:             systemFlags,
		PermanentFlags:    append(slices.Clone(systemFlags), imap.FlagWildcard),
		NumMessages:       uint32(len(v.entries)),
		FirstUnseenSeqNum: firstUnseen,
		UIDNext:           imap.UID(mb.UIDNext),
		UIDValidity:       mb.UIDValidity,
		ReadOnly:          options.ReadOnly,
	}, nil
}

func (s *session) Unselect() error {
	s.view = nil

	return nil
}

func (s *session) Create(name string, _ *imap.CreateOptions) error {
	name = strings.TrimRight(name, string(delim))

	return imapError(s.store.CreateMailbox(ctx(), s.account.ID, name))
}

func (s *session) Delete(name string) error {
	return imapError(s.store.DeleteMailbox(ctx(), s.account.ID, name))
}

func (s *session) Rename(name, newName string, _ *imap.RenameOptions) error {
	newName = strings.TrimRight(newName, string(delim))

	return imapError(s.store.RenameMailbox(ctx(), s.account.ID, name, newName))
}

func (s *session) Subscribe(name string) error {
	return imapError(s.store.SetSubscribed(ctx(), s.account.ID, name, true))
}

func (s *session) Unsubscribe(name string) error {
	return imapError(s.store.SetSubscribed(ctx(), s.account.ID, name, false))
}

func (s *session) Namespace() (*imap.NamespaceData, error) {
	return &imap.NamespaceData{
		Personal: []imap.NamespaceDescriptor{{Delim: delim}},
	}, nil
}

func (s *session) List(
	w *imapserver.ListWriter,
	ref string,
	patterns []string,
	options *imap.ListOptions,
) error {
	if len(patterns) == 0 {
		return w.WriteList(&imap.ListData{
			Attrs: []imap.MailboxAttr{imap.MailboxAttrNoSelect},
			Delim: delim,
		})
	}

	// No special-use mailboxes.
	if options.SelectSpecialUse {
		return nil
	}

	mailboxes, err := s.store.Mailboxes(ctx(), s.account.ID)
	if err != nil {
		return err
	}

	for _, mb := range mailboxes {
		match := slices.ContainsFunc(patterns, func(pattern string) bool {
			return imapserver.MatchList(mb.Name, delim, ref, pattern)
		})
		if !match || (options.SelectSubscribed && !mb.Subscribed) {
			continue
		}

		data := &imap.ListData{Mailbox: mb.Name, Delim: delim}

		if mb.Subscribed {
			data.Attrs = append(data.Attrs, imap.MailboxAttrSubscribed)
		}

		if options.ReturnStatus != nil {
			data.Status = statusData(&mb, options.ReturnStatus)
		}

		if err := w.WriteList(data); err != nil {
			return err
		}
	}

	return nil
}

func (s *session) Status(
	name string,
	options *imap.StatusOptions,
) (*imap.StatusData, error) {
	mb, err := s.mailbox(name)
	if err != nil {
		return nil, err
	}

	return statusData(mb, options), nil
}

func statusData(
	mb *store.Mailbox,
	options *imap.StatusOptions,
) *imap.StatusData {
	data := &imap.StatusData{Mailbox: mb.Name}

	if options.NumMessages {
		data.NumMessages = &mb.Messages
	}

	if options.UIDNext {
		data.UIDNext = imap.UID(mb.UIDNext)
	}

	if options.UIDValidity {
		data.UIDValidity = mb.UIDValidity
	}

	if options.NumUnseen {
		data.NumUnseen = &mb.Unseen
	}

	if options.NumDeleted {
		data.NumDeleted = &mb.Deleted
	}

	if options.Size {
		data.Size = &mb.Size
	}

	if options.NumRecent {
		var zero uint32

		data.NumRecent = &zero
	}

	return data
}

func (s *session) Append(
	name string,
	r imap.LiteralReader,
	options *imap.AppendOptions,
) (*imap.AppendData, error) {
	mb, err := s.mailbox(name)
	if err != nil {
		return nil, &imap.Error{
			Type: imap.StatusResponseTypeNo,
			Code: imap.ResponseCodeTryCreate,
			Text: "No such mailbox",
		}
	}

	raw, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}

	uid, err := s.store.Append(ctx(), mb.ID, raw, flagStrings(options.Flags),
		options.Time)
	if err != nil {
		return nil, err
	}

	return &imap.AppendData{UID: imap.UID(uid), UIDValidity: mb.UIDValidity},
		nil
}

func (s *session) Poll(w *imapserver.UpdateWriter, allowExpunge bool) error {
	if s.view == nil {
		return nil
	}

	return s.view.sync(w, allowExpunge)
}

func (s *session) Idle(w *imapserver.UpdateWriter, stop <-chan struct{}) error {
	if s.view == nil {
		<-stop

		return nil
	}

	ticker := time.NewTicker(idleInterval)
	defer ticker.Stop()

	for {
		if err := s.view.sync(w, true); err != nil {
			return err
		}

		select {
		case <-stop:
			return nil
		case <-ticker.C:
		}
	}
}

func (s *session) Expunge(
	w *imapserver.ExpungeWriter,
	uids *imap.UIDSet,
) error {
	return s.view.expunge(w, uids)
}

func (s *session) Search(
	kind imapserver.NumKind,
	criteria *imap.SearchCriteria,
	options *imap.SearchOptions,
) (*imap.SearchData, error) {
	return s.view.search(kind, criteria, options)
}

func (s *session) Fetch(
	w *imapserver.FetchWriter,
	numSet imap.NumSet,
	options *imap.FetchOptions,
) error {
	return s.view.fetch(w, numSet, options)
}

func (s *session) Store(
	w *imapserver.FetchWriter,
	numSet imap.NumSet,
	flags *imap.StoreFlags,
	_ *imap.StoreOptions,
) error {
	return s.view.storeFlags(w, numSet, flags)
}

func (s *session) Copy(
	numSet imap.NumSet,
	dest string,
) (*imap.CopyData, error) {
	data, _, err := s.copy(numSet, dest)

	return data, err
}

func (s *session) Move(
	w *imapserver.MoveWriter,
	numSet imap.NumSet,
	dest string,
) error {
	if s.view.readOnly {
		return errReadOnly
	}

	data, moved, err := s.copy(numSet, dest)
	if err != nil {
		return err
	}

	if err := s.store.Remove(ctx(), s.view.mailbox.ID, moved); err != nil {
		return err
	}

	if err := w.WriteCopyData(data); err != nil {
		return err
	}

	return s.view.removeUIDs(moved, w.WriteExpunge)
}

func (s *session) copy(
	numSet imap.NumSet,
	dest string,
) (*imap.CopyData, []uint32, error) {
	mb, err := s.mailbox(dest)
	if err != nil {
		return nil, nil, &imap.Error{
			Type: imap.StatusResponseTypeNo,
			Code: imap.ResponseCodeTryCreate,
			Text: "No such mailbox",
		}
	}

	var uids []uint32
	for _, i := range s.view.resolve(numSet) {
		uids = append(uids, uint32(s.view.entries[i].uid))
	}

	srcUIDs, destUIDs, err := s.store.Copy(ctx(), s.view.mailbox.ID, uids,
		mb.ID)
	if err != nil {
		return nil, nil, err
	}

	data := &imap.CopyData{UIDValidity: mb.UIDValidity}

	for i := range srcUIDs {
		data.SourceUIDs.AddNum(imap.UID(srcUIDs[i]))
		data.DestUIDs.AddNum(imap.UID(destUIDs[i]))
	}

	return data, srcUIDs, nil
}

func flagStrings(flags []imap.Flag) []string {
	l := make([]string, len(flags))
	for i, f := range flags {
		l[i] = string(f)
	}

	return l
}

func imapFlags(flags []string) []imap.Flag {
	l := make([]imap.Flag, len(flags))
	for i, f := range flags {
		l[i] = imap.Flag(f)
	}

	return l
}
