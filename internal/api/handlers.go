package api

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/plivox/postiche/internal/store"
)

// Queue

// QueueMessage is a queued message with its decoded content.
type QueueMessage struct {
	*store.QueueMessage
	Content *Content `json:"content"`
}

// Message is a message in a mailbox, with its decoded content when shown.
type Message struct {
	*store.Entry
	Content *Content `json:"content,omitempty"`
}

// CreatedAccount answers POST /api/accounts.
type CreatedAccount struct {
	*store.Account
	Delivered int `json:"delivered"`
}

// AccountDetails is an account with its mailboxes.
type AccountDetails struct {
	*store.Account
	Mailboxes []store.Mailbox `json:"mailboxes"`
}

func (s *server) listQueue(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))

	messages, err := s.store.Queue(r.Context(), store.QueueFilter{
		Status: r.URL.Query().Get("status"),
		Limit:  limit,
	})
	if err != nil {
		writeStoreError(w, err)

		return
	}

	writeJSON(w, http.StatusOK, messages)
}

func (s *server) getQueueMessage(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}

	msg, err := s.store.QueueMessage(r.Context(), id)
	if err != nil {
		writeStoreError(w, err)

		return
	}

	raw, err := s.store.QueueRaw(r.Context(), id)
	if err != nil {
		writeStoreError(w, err)

		return
	}

	writeJSON(w, http.StatusOK, QueueMessage{msg, parse(raw)})
}

func (s *server) getQueueRaw(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}

	raw, err := s.store.QueueRaw(r.Context(), id)
	if err != nil {
		writeStoreError(w, err)

		return
	}

	writeRaw(w, raw)
}

func (s *server) deleteQueueMessage(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}

	if err := s.store.DeleteQueueMessage(r.Context(), id); err != nil {
		writeStoreError(w, err)

		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func (s *server) purgeQueue(w http.ResponseWriter, r *http.Request) {
	n, err := s.store.PurgeQueue(r.Context())
	if err != nil {
		writeStoreError(w, err)

		return
	}

	writeJSON(w, http.StatusOK, map[string]int64{"deleted": n})
}

// Accounts

func (s *server) listAccounts(w http.ResponseWriter, r *http.Request) {
	accounts, err := s.store.Accounts(r.Context())
	if err != nil {
		writeStoreError(w, err)

		return
	}

	writeJSON(w, http.StatusOK, accounts)
}

func (s *server) createAccount(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Address  string `json:"address"`
		Password string `json:"password"`
	}

	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())

		return
	}

	account, delivered, err := s.store.CreateAccount(r.Context(),
		req.Address, req.Password)
	if err != nil {
		writeStoreError(w, err)

		return
	}

	writeJSON(w, http.StatusCreated, CreatedAccount{account, delivered})
}

func (s *server) getAccount(w http.ResponseWriter, r *http.Request) {
	account, ok := s.account(w, r)
	if !ok {
		return
	}

	mailboxes, err := s.store.Mailboxes(r.Context(), account.ID)
	if err != nil {
		writeStoreError(w, err)

		return
	}

	writeJSON(w, http.StatusOK, AccountDetails{account, mailboxes})
}

func (s *server) deleteAccount(w http.ResponseWriter, r *http.Request) {
	err := s.store.DeleteAccount(r.Context(), r.PathValue("address"))
	if err != nil {
		writeStoreError(w, err)

		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// fetch returns the unseen messages of a mailbox, INBOX by default, and
// marks them as seen, as a mail client checking for new mail.
func (s *server) fetch(w http.ResponseWriter, r *http.Request) {
	account, ok := s.account(w, r)
	if !ok {
		return
	}

	name := r.URL.Query().Get("mailbox")
	if name == "" {
		name = store.Inbox
	}

	mb, err := s.store.Mailbox(r.Context(), account.ID, name)
	if err != nil {
		writeStoreError(w, err)

		return
	}

	entries, err := s.store.Entries(r.Context(), mb.ID)
	if err != nil {
		writeStoreError(w, err)

		return
	}

	messages := []Message{}

	for _, e := range entries {
		if e.HasFlag(store.FlagSeen) {
			continue
		}

		raw, err := s.store.Raw(r.Context(), e.MessageID)
		if err != nil {
			writeStoreError(w, err)

			return
		}

		e.Flags, err = s.store.SetFlags(r.Context(), mb.ID, e.UID,
			append(e.Flags, store.FlagSeen))
		if err != nil {
			writeStoreError(w, err)

			return
		}

		messages = append(messages, Message{&e, parse(raw)})
	}

	writeJSON(w, http.StatusOK, messages)
}

// Mailboxes

func (s *server) listMailboxes(w http.ResponseWriter, r *http.Request) {
	account, ok := s.account(w, r)
	if !ok {
		return
	}

	mailboxes, err := s.store.Mailboxes(r.Context(), account.ID)
	if err != nil {
		writeStoreError(w, err)

		return
	}

	writeJSON(w, http.StatusOK, mailboxes)
}

func (s *server) listMessages(w http.ResponseWriter, r *http.Request) {
	mb, ok := s.mailbox(w, r)
	if !ok {
		return
	}

	entries, err := s.store.Entries(r.Context(), mb.ID)
	if err != nil {
		writeStoreError(w, err)

		return
	}

	unseen := r.URL.Query().Get("unseen") == "true"
	l := []store.Entry{}

	for _, e := range entries {
		if !unseen || !e.HasFlag(store.FlagSeen) {
			l = append(l, e)
		}
	}

	writeJSON(w, http.StatusOK, l)
}

func (s *server) getMessage(w http.ResponseWriter, r *http.Request) {
	e, raw, ok := s.message(w, r)
	if !ok {
		return
	}

	writeJSON(w, http.StatusOK, Message{e, parse(raw)})
}

func (s *server) getMessageRaw(w http.ResponseWriter, r *http.Request) {
	_, raw, ok := s.message(w, r)
	if !ok {
		return
	}

	writeRaw(w, raw)
}

func (s *server) deleteMessage(w http.ResponseWriter, r *http.Request) {
	mb, ok := s.mailbox(w, r)
	if !ok {
		return
	}

	uid, ok := pathUID(w, r)
	if !ok {
		return
	}

	if _, err := s.store.Entry(r.Context(), mb.ID, uid); err != nil {
		writeStoreError(w, err)

		return
	}

	if err := s.store.Remove(r.Context(), mb.ID, []uint32{uid}); err != nil {
		writeStoreError(w, err)

		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// Path helpers: on error, they answer the request and return false.

func (s *server) account(
	w http.ResponseWriter,
	r *http.Request,
) (*store.Account, bool) {
	account, err := s.store.Account(r.Context(), r.PathValue("address"))
	if err != nil {
		writeStoreError(w, err)

		return nil, false
	}

	return account, true
}

func (s *server) mailbox(
	w http.ResponseWriter,
	r *http.Request,
) (*store.Mailbox, bool) {
	account, ok := s.account(w, r)
	if !ok {
		return nil, false
	}

	mb, err := s.store.Mailbox(r.Context(), account.ID, r.PathValue("mailbox"))
	if err != nil {
		writeStoreError(w, err)

		return nil, false
	}

	return mb, true
}

func (s *server) message(
	w http.ResponseWriter,
	r *http.Request,
) (*store.Entry, []byte, bool) {
	mb, ok := s.mailbox(w, r)
	if !ok {
		return nil, nil, false
	}

	uid, ok := pathUID(w, r)
	if !ok {
		return nil, nil, false
	}

	e, err := s.store.Entry(r.Context(), mb.ID, uid)
	if err != nil {
		writeStoreError(w, err)

		return nil, nil, false
	}

	raw, err := s.store.Raw(r.Context(), e.MessageID)
	if err != nil {
		writeStoreError(w, err)

		return nil, nil, false
	}

	return e, raw, true
}

func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid id")

		return 0, false
	}

	return id, true
}

func pathUID(w http.ResponseWriter, r *http.Request) (uint32, bool) {
	uid, err := strconv.ParseUint(r.PathValue("uid"), 10, 32)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid uid")

		return 0, false
	}

	return uint32(uid), true
}
