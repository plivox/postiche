package imapd

import (
	"bufio"
	"bytes"
	"errors"
	"slices"
	"strings"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/emersion/go-message/textproto"
	"github.com/plivox/postiche/internal/store"
)

var errReadOnly = &imap.Error{
	Type: imap.StatusResponseTypeNo,
	Text: "Mailbox is read-only",
}

// view is what a session knows of the selected mailbox. The message sequence
// numbers are indexes in entries, plus one. sync brings it up to date with
// the store and tells the client what changed.
type view struct {
	store     *store.Store
	mailbox   *store.Mailbox
	readOnly  bool
	entries   []viewEntry
	searchRes imap.UIDSet
}

type viewEntry struct {
	uid   imap.UID
	flags []string
}

func (v *view) sync(w *imapserver.UpdateWriter, allowExpunge bool) error {
	current, err := v.store.Entries(ctx(), v.mailbox.ID)
	if err != nil {
		return err
	}

	flags := make(map[imap.UID][]string, len(current))
	for _, e := range current {
		flags[imap.UID(e.UID)] = e.Flags
	}

	if allowExpunge {
		var gone []uint32

		for _, e := range v.entries {
			if _, ok := flags[e.uid]; !ok {
				gone = append(gone, uint32(e.uid))
			}
		}

		if err := v.removeUIDs(gone, w.WriteExpunge); err != nil {
			return err
		}
	}

	for i := range v.entries {
		e := &v.entries[i]

		f, ok := flags[e.uid]
		if !ok || slices.Equal(f, e.flags) {
			continue
		}

		e.flags = f

		err := w.WriteMessageFlags(uint32(i)+1, e.uid, imapFlags(f))
		if err != nil {
			return err
		}
	}

	var last imap.UID
	if n := len(v.entries); n > 0 {
		last = v.entries[n-1].uid
	}

	added := false

	for _, e := range current {
		if imap.UID(e.UID) > last {
			v.entries = append(v.entries, viewEntry{
				uid:   imap.UID(e.UID),
				flags: e.Flags,
			})
			added = true
		}
	}

	if added {
		return w.WriteNumMessages(uint32(len(v.entries)))
	}

	return nil
}

// removeUIDs removes messages from the view, and reports their sequence
// numbers with expunge, last first so that the numbers stay valid.
func (v *view) removeUIDs(uids []uint32, expunge func(uint32) error) error {
	for i := len(v.entries) - 1; i >= 0; i-- {
		if !slices.Contains(uids, uint32(v.entries[i].uid)) {
			continue
		}

		v.entries = slices.Delete(v.entries, i, i+1)

		if err := expunge(uint32(i) + 1); err != nil {
			return err
		}
	}

	return nil
}

func (v *view) expunge(w *imapserver.ExpungeWriter, uids *imap.UIDSet) error {
	if v.readOnly {
		return errReadOnly
	}

	current, err := v.store.Entries(ctx(), v.mailbox.ID)
	if err != nil {
		return err
	}

	var deleted []uint32

	for _, e := range current {
		if e.HasFlag(store.FlagDeleted) &&
			(uids == nil || uids.Contains(imap.UID(e.UID))) {
			deleted = append(deleted, e.UID)
		}
	}

	if len(deleted) == 0 {
		return nil
	}

	if err := v.store.Remove(ctx(), v.mailbox.ID, deleted); err != nil {
		return err
	}

	return v.removeUIDs(deleted, w.WriteExpunge)
}

// resolve returns the indexes in entries of the messages in numSet.
func (v *view) resolve(numSet imap.NumSet) []int {
	numSet = v.staticNumSet(numSet)

	var l []int

	for i, e := range v.entries {
		var ok bool

		switch set := numSet.(type) {
		case imap.SeqSet:
			ok = set.Contains(uint32(i) + 1)
		case imap.UIDSet:
			ok = set.Contains(e.uid)
		}

		if ok {
			l = append(l, i)
		}
	}

	return l
}

// staticNumSet replaces "*" by the last sequence number or UID, and "$" by
// the result of the last SEARCH SAVE.
func (v *view) staticNumSet(numSet imap.NumSet) imap.NumSet {
	if imap.IsSearchRes(numSet) {
		return v.searchRes
	}

	switch set := numSet.(type) {
	case imap.SeqSet:
		set = slices.Clone(set)
		last := uint32(len(v.entries))

		for i := range set {
			staticRange(&set[i].Start, &set[i].Stop, last)
		}

		return set
	case imap.UIDSet:
		set = slices.Clone(set)

		var last uint32
		if n := len(v.entries); n > 0 {
			last = uint32(v.entries[n-1].uid)
		}

		for i := range set {
			staticRange((*uint32)(&set[i].Start), (*uint32)(&set[i].Stop), last)
		}

		return set
	}

	return numSet
}

func staticRange(start, stop *uint32, last uint32) {
	dynamic := *start == 0 || *stop == 0

	if *start == 0 {
		*start = last
	}

	if *stop == 0 {
		*stop = last
	}

	if dynamic && *start > *stop {
		*start, *stop = *stop, *start
	}
}

func (v *view) fetch(
	w *imapserver.FetchWriter,
	numSet imap.NumSet,
	options *imap.FetchOptions,
) error {
	markSeen := false

	if !v.readOnly {
		for _, bs := range options.BodySection {
			markSeen = markSeen || !bs.Peek
		}

		for _, bs := range options.BinarySection {
			markSeen = markSeen || !bs.Peek
		}
	}

	needRaw := options.Envelope || options.BodyStructure != nil ||
		len(options.BodySection) > 0 || len(options.BinarySection) > 0 ||
		len(options.BinarySectionSize) > 0

	for _, i := range v.resolve(numSet) {
		ve := &v.entries[i]

		e, err := v.store.Entry(ctx(), v.mailbox.ID, uint32(ve.uid))
		if errors.Is(err, store.ErrNotFound) {
			continue // expunged by another session
		} else if err != nil {
			return err
		}

		var raw []byte
		if needRaw {
			if raw, err = v.store.Raw(ctx(), e.MessageID); err != nil {
				return err
			}
		}

		writeFlags := options.Flags

		if markSeen && !e.HasFlag(store.FlagSeen) {
			flags := append(e.Flags, store.FlagSeen)

			ve.flags, err = v.store.SetFlags(ctx(), v.mailbox.ID, e.UID, flags)
			if err != nil {
				return err
			}

			writeFlags = true
		}

		rw := w.CreateMessage(uint32(i) + 1)
		rw.WriteUID(ve.uid)

		if writeFlags {
			rw.WriteFlags(imapFlags(ve.flags))
		}

		if options.InternalDate {
			rw.WriteInternalDate(e.InternalDate)
		}

		if options.RFC822Size {
			rw.WriteRFC822Size(e.Size)
		}

		if err := writeContent(rw, raw, options); err != nil {
			return err
		}

		if err := rw.Close(); err != nil {
			return err
		}
	}

	return nil
}

func writeContent(
	w *imapserver.FetchResponseWriter,
	raw []byte,
	options *imap.FetchOptions,
) error {
	if options.Envelope {
		br := bufio.NewReader(bytes.NewReader(raw))
		if header, err := textproto.ReadHeader(br); err == nil {
			w.WriteEnvelope(imapserver.ExtractEnvelope(header))
		}
	}

	if options.BodyStructure != nil {
		w.WriteBodyStructure(
			imapserver.ExtractBodyStructure(bytes.NewReader(raw)),
		)
	}

	for _, bs := range options.BodySection {
		buf := imapserver.ExtractBodySection(bytes.NewReader(raw), bs)
		if err := writeLiteral(
			w.WriteBodySection(bs, int64(len(buf))),
			buf,
		); err != nil {
			return err
		}
	}

	for _, bs := range options.BinarySection {
		buf := imapserver.ExtractBinarySection(bytes.NewReader(raw), bs)
		if err := writeLiteral(
			w.WriteBinarySection(bs, int64(len(buf))),
			buf,
		); err != nil {
			return err
		}
	}

	for _, bss := range options.BinarySectionSize {
		n := imapserver.ExtractBinarySectionSize(bytes.NewReader(raw), bss)
		w.WriteBinarySectionSize(bss, n)
	}

	return nil
}

func writeLiteral(wc interface {
	Write([]byte) (int, error)
	Close() error
}, buf []byte,
) error {
	_, err := wc.Write(buf)
	if closeErr := wc.Close(); err == nil {
		err = closeErr
	}

	return err
}

func (v *view) storeFlags(
	w *imapserver.FetchWriter,
	numSet imap.NumSet,
	sf *imap.StoreFlags,
) error {
	if v.readOnly {
		return errReadOnly
	}

	for _, i := range v.resolve(numSet) {
		e := &v.entries[i]

		var flags []string

		switch sf.Op {
		case imap.StoreFlagsSet:
			flags = flagStrings(sf.Flags)
		case imap.StoreFlagsAdd:
			flags = append(slices.Clone(e.flags), flagStrings(sf.Flags)...)
		case imap.StoreFlagsDel:
			flags = slices.DeleteFunc(
				slices.Clone(e.flags),
				func(f string) bool {
					return slices.ContainsFunc(
						sf.Flags,
						func(d imap.Flag) bool {
							return strings.EqualFold(f, string(d))
						},
					)
				},
			)
		}

		saved, err := v.store.SetFlags(
			ctx(),
			v.mailbox.ID,
			uint32(e.uid),
			flags,
		)
		if err != nil {
			return err
		}

		e.flags = saved

		if !sf.Silent {
			rw := w.CreateMessage(uint32(i) + 1)
			rw.WriteUID(e.uid)
			rw.WriteFlags(imapFlags(e.flags))

			if err := rw.Close(); err != nil {
				return err
			}
		}
	}

	return nil
}
