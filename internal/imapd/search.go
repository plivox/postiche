package imapd

// The matching below is adapted from go-imap's imapmemserver (MIT license,
// Copyright The Go-IMAP Authors, Proton Technologies AG and Simon Ser).

import (
	"bytes"
	"io"
	"strings"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapserver"
	gomessage "github.com/emersion/go-message"
	"github.com/emersion/go-message/mail"
	"github.com/plivox/postiche/internal/store"
)

func (v *view) search(
	kind imapserver.NumKind,
	criteria *imap.SearchCriteria,
	options *imap.SearchOptions,
) (*imap.SearchData, error) {
	v.staticSearchCriteria(criteria)

	entries, err := v.store.Entries(ctx(), v.mailbox.ID)
	if err != nil {
		return nil, err
	}

	byUID := make(map[imap.UID]*store.Entry, len(entries))
	for i := range entries {
		byUID[imap.UID(entries[i].UID)] = &entries[i]
	}

	var (
		data   imap.SearchData
		seqSet imap.SeqSet
		uidSet imap.UIDSet
	)

	for i, ve := range v.entries {
		e, ok := byUID[ve.uid]
		if !ok {
			continue
		}

		seqNum := uint32(i) + 1
		m := &searchMessage{view: v, entry: e}

		if !m.match(seqNum, criteria) {
			continue
		}

		uidSet.AddNum(ve.uid)

		num := seqNum
		if kind == imapserver.NumKindUID {
			num = uint32(ve.uid)
		} else {
			seqSet.AddNum(seqNum)
		}

		if data.Min == 0 || num < data.Min {
			data.Min = num
		}

		if num > data.Max {
			data.Max = num
		}

		data.Count++
	}

	if kind == imapserver.NumKindUID {
		data.All = uidSet
	} else {
		data.All = seqSet
	}

	if options.ReturnSave {
		v.searchRes = uidSet
	}

	return &data, nil
}

func (v *view) staticSearchCriteria(criteria *imap.SearchCriteria) {
	seqNums := make([]imap.SeqSet, 0, len(criteria.SeqNum))

	for _, seqSet := range criteria.SeqNum {
		switch set := v.staticNumSet(seqSet).(type) {
		case imap.SeqSet:
			seqNums = append(seqNums, set)
		case imap.UIDSet: // with SEARCHRES
			criteria.UID = append(criteria.UID, set)
		}
	}

	criteria.SeqNum = seqNums

	for i, uidSet := range criteria.UID {
		criteria.UID[i] = v.staticNumSet(uidSet).(imap.UIDSet)
	}

	for i := range criteria.Not {
		v.staticSearchCriteria(&criteria.Not[i])
	}

	for i := range criteria.Or {
		for j := range criteria.Or[i] {
			v.staticSearchCriteria(&criteria.Or[i][j])
		}
	}
}

// searchMessage loads the message content only if the criteria need it.
type searchMessage struct {
	view  *view
	entry *store.Entry
	raw   []byte
}

func (m *searchMessage) content() *gomessage.Entity {
	if m.raw == nil {
		m.raw, _ = m.view.store.Raw(ctx(), m.entry.MessageID)
	}

	e, _ := gomessage.Read(bytes.NewReader(m.raw))
	if e == nil {
		e, _ = gomessage.New(gomessage.Header{}, bytes.NewReader(nil))
	}

	return e
}

func (m *searchMessage) hasFlag(flag imap.Flag) bool {
	for _, f := range m.entry.Flags {
		if strings.EqualFold(f, string(flag)) {
			return true
		}
	}

	return false
}

//nolint:gocyclo // one test per criterion
func (m *searchMessage) match(seqNum uint32, c *imap.SearchCriteria) bool {
	for _, seqSet := range c.SeqNum {
		if !seqSet.Contains(seqNum) {
			return false
		}
	}

	for _, uidSet := range c.UID {
		if !uidSet.Contains(imap.UID(m.entry.UID)) {
			return false
		}
	}

	if !matchDate(m.entry.InternalDate, c.Since, c.Before) {
		return false
	}

	for _, flag := range c.Flag {
		if !m.hasFlag(flag) {
			return false
		}
	}

	for _, flag := range c.NotFlag {
		if m.hasFlag(flag) {
			return false
		}
	}

	if c.Larger != 0 && m.entry.Size <= c.Larger {
		return false
	}

	if c.Smaller != 0 && m.entry.Size >= c.Smaller {
		return false
	}

	if len(c.Header) > 0 || !c.SentSince.IsZero() || !c.SentBefore.IsZero() {
		header := mail.Header{Header: m.content().Header}

		for _, f := range c.Header {
			if !matchHeaderFields(header.FieldsByKey(f.Key), f.Value) {
				return false
			}
		}

		if !c.SentSince.IsZero() || !c.SentBefore.IsZero() {
			t, err := header.Date()
			if err != nil || !matchDate(t, c.SentSince, c.SentBefore) {
				return false
			}
		}
	}

	for _, text := range c.Text {
		if !matchEntity(m.content(), text, true) {
			return false
		}
	}

	for _, body := range c.Body {
		if !matchEntity(m.content(), body, false) {
			return false
		}
	}

	for _, not := range c.Not {
		if m.match(seqNum, &not) {
			return false
		}
	}

	for _, or := range c.Or {
		if !m.match(seqNum, &or[0]) && !m.match(seqNum, &or[1]) {
			return false
		}
	}

	return true
}

func matchDate(t, since, before time.Time) bool {
	// RFC 3501 requires a comparison without time zone.
	t = time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)

	if !since.IsZero() && t.Before(since) {
		return false
	}

	if !before.IsZero() && !t.Before(before) {
		return false
	}

	return true
}

func matchHeaderFields(fields gomessage.HeaderFields, pattern string) bool {
	if pattern == "" {
		return fields.Len() > 0
	}

	pattern = strings.ToLower(pattern)

	for fields.Next() {
		v, _ := fields.Text()
		if strings.Contains(strings.ToLower(v), pattern) {
			return true
		}
	}

	return false
}

func matchEntity(e *gomessage.Entity, pattern string, header bool) bool {
	if pattern == "" {
		return true
	}

	if header && matchHeaderFields(e.Header.Fields(), pattern) {
		return true
	}

	if mr := e.MultipartReader(); mr != nil {
		for {
			part, err := mr.NextPart()
			if err != nil {
				return false // io.EOF included: no part matched
			}

			if matchEntity(part, pattern, header) {
				return true
			}
		}
	}

	t, _, err := e.Header.ContentType()
	if err != nil ||
		!strings.HasPrefix(t, "text/") && !strings.HasPrefix(t, "message/") {
		return false
	}

	buf, err := io.ReadAll(e.Body)
	if err != nil {
		return false
	}

	return bytes.Contains(bytes.ToLower(buf), bytes.ToLower([]byte(pattern)))
}
