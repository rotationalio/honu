package client

import (
	"context"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
)

const backupEP = "/v1/backup"

// BackupOptions selects what a backup holds. The zero value is a backup of every
// database with its version history.
type BackupOptions struct {
	Database string // the only database to back up, or empty for every database
	History  string // api.BackupHistoryFull (the default), BackupHistoryNone, or BackupHistoryRestart
}

// Backup writes a backup of the replica to w, as a gzipped tar archive that honudb
// restore reads, and returns the number of bytes written. opts may be nil. It needs
// the credentials of the replica, and does not use the database of the DSN.
//
// If it returns an error, w may hold part of a backup, which must be discarded. A
// *errors.StatusError with a 429 means that another backup is running. The timeout of
// the client, if it has one, includes the download, so limit a backup with ctx instead.
func (s *APIv1) Backup(ctx context.Context, w io.Writer, opts *BackupOptions) (n int64, err error) {
	params := url.Values{}
	if opts != nil {
		if opts.Database != "" {
			params.Set("db", opts.Database)
		}
		if opts.History != "" {
			params.Set("history", opts.History)
		}
	}

	var req *http.Request
	if req, err = s.NewRequest(ctx, http.MethodGet, backupEP, nil, &params); err != nil {
		return 0, err
	}

	var rep *http.Response
	if rep, err = s.client.Do(req); err != nil {
		return 0, fmt.Errorf("could not execute request: %w", err)
	}
	defer rep.Body.Close()

	if rep.StatusCode != http.StatusOK {
		return 0, decodeError(rep)
	}

	if mediaType, _, perr := mime.ParseMediaType(rep.Header.Get("Content-Type")); perr != nil || mediaType != "application/gzip" {
		return 0, fmt.Errorf("%w: %q", ErrUnexpectedContentType, rep.Header.Get("Content-Type"))
	}

	if n, err = io.Copy(w, rep.Body); err != nil {
		return n, fmt.Errorf("could not download the backup: %w", err)
	}
	return n, nil
}
