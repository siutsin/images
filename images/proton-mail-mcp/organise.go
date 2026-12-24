package main

import (
	"context"
	"slices"
	"strings"
	"time"
)

const (
	trash        = "Trash"
	foldersPath  = "Folders/"
	labelsPath   = "Labels/"
	maxIDs       = 50
	movesPerHour = 200
)

// openIDs opens the folder of the ids. All ids must be from that folder.
func (s *server) openIDs(ctx context.Context, ids []string, write bool) (*session, []uint64, error) {
	first, uids, err := s.parseIDs(ids)
	if err != nil {
		return nil, nil, err
	}
	imap, err := s.connect(ctx)
	if err != nil {
		return nil, nil, err
	}
	validity, err := imap.open(first.folder, write)
	if err == nil && validity != first.validity {
		err = errMissing
	}
	if err != nil {
		imap.close()
		return nil, nil, err
	}
	return imap, uids, nil
}

// parseIDs returns the first reference and all UIDs.
func (s *server) parseIDs(ids []string) (first reference, uids []uint64, err error) {
	if len(ids) == 0 {
		return first, nil, errInvalid
	}
	if len(ids) > maxIDs {
		return first, nil, userError("give at most 50 message ids")
	}
	for i, id := range ids {
		ref, err := s.parseID(id)
		if err != nil {
			return first, nil, err
		}
		if i == 0 {
			first = ref
		}
		if ref.folder != first.folder || ref.validity != first.validity {
			return first, nil, userError("give ids from one folder at a time")
		}
		if !slices.Contains(uids, ref.uid) {
			uids = append(uids, ref.uid)
		}
	}
	return first, uids, nil
}

// openWrite is openIDs for a change.
func (s *server) openWrite(ctx context.Context, args arguments) (*session, []uint64, error) {
	imap, uids, err := s.openIDs(ctx, args.list("ids"), true)
	if err != nil {
		return nil, nil, err
	}
	if err := imap.present(uids); err != nil {
		imap.close()
		return nil, nil, err
	}
	return imap, uids, nil
}

// present checks that the open folder has all messages, because Bridge also
// answers OK to a change of messages that are gone.
func (s *session) present(uids []uint64) error {
	rows, err := s.fetch(uids, "FLAGS", "FLAGS (")
	if err != nil {
		return err
	}
	for _, uid := range uids {
		if !slices.ContainsFunc(rows, func(f fetched) bool { return f.uid == uid }) {
			return errMissing
		}
	}
	return nil
}

func (s *server) mark(ctx context.Context, args arguments) (result, error) {
	var changes []string
	for _, change := range []struct{ key, flag string }{{"read", `\Seen`}, {"starred", `\Flagged`}} {
		on, set, err := args.flag(change.key)
		if err != nil {
			return result{}, err
		}
		if set {
			sign := "-"
			if on {
				sign = "+"
			}
			changes = append(changes, sign+"FLAGS.SILENT ("+change.flag+")")
		}
	}
	if len(changes) == 0 {
		return result{}, errInvalid
	}
	res := result{ids: args.list("ids"), folder: s.folderOf(args.list("ids"))}
	imap, uids, err := s.openWrite(ctx, args)
	if err != nil {
		return res, err
	}
	defer imap.close()
	for _, change := range changes {
		if _, err := imap.command("UID STORE " + uidSet(uids) + " " + change); err != nil {
			return res, err
		}
	}
	res.n, res.text = len(uids), "Done."
	return res, nil
}

// checkMove allows only moves that Bridge does as a plain move. Bridge deletes
// a message for good when it leaves Trash and no other folder holds it, so the
// source must be a real folder that is not the destination.
func checkMove(from, to string) error {
	system := []string{inbox, "Archive", "Spam", trash}
	if !slices.Contains(system, to) && !validFolder(to, foldersPath) {
		return userError("the destination must be INBOX, Archive, Spam, Trash or a folder under Folders/")
	}
	if !slices.Contains(append(system, "Sent", drafts), from) && !validFolder(from, foldersPath) {
		return userError("cannot move from this folder, search the message in its own folder first")
	}
	if strings.EqualFold(from, to) {
		return userError("the message is already in that folder")
	}
	if from == drafts && to != trash || from == "Sent" && to == inbox {
		return userError("Bridge does not allow this move")
	}
	return nil
}

func (s *server) move(ctx context.Context, args arguments) (result, error) {
	first, _, err := s.parseIDs(args.list("ids"))
	from, to := first.folder, canonical(args.text("folder"))
	res := result{ids: args.list("ids"), folder: from, dest: to}
	if err != nil {
		return res, err
	}
	if err = checkMove(from, to); err != nil {
		return res, err
	}
	imap, uids, err := s.openWrite(ctx, args)
	if err != nil {
		return res, err
	}
	defer imap.close()
	if to == trash {
		if err := imap.checkTrash(from, uids); err != nil {
			return res, err
		}
	}
	if !allow(&s.moves, time.Hour, movesPerHour, len(uids)) {
		return res, errHourly
	}
	if _, err := imap.command("UID MOVE " + uidSet(uids) + " " + quote(encodeFolder(to))); err != nil {
		return res, err
	}
	res.n, res.text = len(uids), "Moved. The ids are no longer valid, search again."
	return res, nil
}

// checkTrash refuses messages that Trash already has. Mail to yourself is in
// INBOX and Sent. After one copy goes to Trash, Bridge can still show the other
// for a while, and a second move to Trash deletes the message for good.
func (s *session) checkTrash(from string, uids []uint64) error {
	rows, err := s.fetchBody(uids, internalPeek)
	if err != nil {
		return err
	}
	if len(rows) != len(uids) || slices.ContainsFunc(rows, func(f fetched) bool { return f.internalID() == "" }) {
		return userError("Bridge gave no id for a message, so nothing was moved")
	}
	held, err := s.trashHolds(rows)
	if err != nil {
		return err
	}
	if held {
		return userError("a message is already in Trash, nothing was moved, search again later")
	}
	if _, err := s.open(from, true); err != nil {
		return err
	}
	return s.present(uids)
}

func (s *server) label(ctx context.Context, args arguments) (result, error) {
	first, _, err := s.parseIDs(args.list("ids"))
	from, label := first.folder, args.text("label")
	res := result{ids: args.list("ids"), folder: from, dest: label}
	if err != nil {
		return res, err
	}
	remove, _, err := args.flag("remove")
	if err != nil {
		return res, err
	}
	if !validFolder(label, labelsPath) {
		return res, userError("the label must be under Labels/")
	}
	if remove != (from == label) {
		return res, userError("to add a label use ids from another folder, to remove it use ids from a search in that label")
	}
	imap, uids, err := s.openWrite(ctx, args)
	if err != nil {
		return res, err
	}
	defer imap.close()
	set := uidSet(uids)
	commands := []string{"UID COPY " + set + " " + quote(encodeFolder(label))}
	if remove {
		// In a label folder, Bridge only removes the label.
		commands = []string{"UID STORE " + set + ` +FLAGS.SILENT (\Deleted)`, "UID EXPUNGE " + set}
	}
	for _, command := range commands {
		if _, err := imap.command(command); err != nil {
			return res, err
		}
	}
	res.n, res.text = len(uids), "Done."
	return res, nil
}

func (s *server) createFolder(ctx context.Context, args arguments) (result, error) {
	name := args.text("name")
	return s.changeFolder(ctx, result{folder: name}, "CREATE", name)
}

func (s *server) renameFolder(ctx context.Context, args arguments) (result, error) {
	name, renamed := args.text("name"), args.text("new_name")
	res := result{folder: name, dest: renamed}
	if strings.HasPrefix(name, foldersPath) != strings.HasPrefix(renamed, foldersPath) {
		return res, userError("a folder cannot become a label, or a label a folder")
	}
	return s.changeFolder(ctx, res, "RENAME", name, renamed)
}

func (s *server) changeFolder(ctx context.Context, res result, command string, names ...string) (result, error) {
	for _, name := range names {
		if !validFolder(name, foldersPath) && !validFolder(name, labelsPath) {
			return res, userError("the name must be under Folders/ or Labels/")
		}
		command += " " + quote(encodeFolder(name))
	}
	imap, err := s.connect(ctx)
	if err != nil {
		return res, err
	}
	defer imap.close()
	if _, err := imap.command(command); err != nil {
		return res, err
	}
	res.n, res.text = 1, "Done."
	return res, nil
}

// validFolder accepts a clean path below prefix.
func validFolder(name, prefix string) bool {
	rest, ok := strings.CutPrefix(name, prefix)
	return ok && len(name) <= 300 && cleanField(rest, 300) == rest && !slices.Contains(strings.Split(rest, "/"), "")
}

// canonical writes the inbox as Bridge does. It ignores case there only.
func canonical(folder string) string {
	if strings.EqualFold(folder, inbox) {
		return inbox
	}
	return folder
}

// folderOf returns the folder of the first id, or "" if the id is not valid.
func (s *server) folderOf(ids []string) string {
	if len(ids) == 0 {
		return ""
	}
	ref, err := s.parseID(ids[0])
	if err != nil {
		return ""
	}
	return ref.folder
}

// allow counts n events in a sliding window.
func allow(events *[]time.Time, window time.Duration, limit, n int) bool {
	now := time.Now()
	*events = slices.DeleteFunc(*events, func(t time.Time) bool { return now.Sub(t) >= window })
	if len(*events)+n > limit {
		return false
	}
	*events = append(*events, slices.Repeat([]time.Time{now}, n)...)
	return true
}
