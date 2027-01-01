package server

import (
	"net/http"
	"net/url"
	"time"

	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/logger"
	"go.rtnl.ai/honu/pkg/server/render"
	"go.rtnl.ai/honu/pkg/store"
)

// The content type of a backup, which is a gzipped tar archive.
const backupContentType = "application/gzip"

// Backup streams a backup of the replica: a gzipped tar archive that honudb restore
// reads. The query can limit it to one database (db=NAME) and select the version
// history that it holds (history=full, none, or restart).
//
// The reply is 429 if a backup that this request cannot share is running, and 503 if
// the databases cannot be copied within the backup timeout. Once the archive has
// started, a failure aborts the response, so that the client does not take part of a
// backup for the whole of it. A client that stalls for longer than the write timeout
// is cut off, so that it does not keep the backup running.
//
// A HEAD request receives the headers without taking a backup.
func (s *Server) Backup(w http.ResponseWriter, r *http.Request) (err error) {
	var opts store.BackupOptions
	if opts, err = parseBackupOptions(r.URL.Query()); err != nil {
		return err
	}

	if r.Method == http.MethodHead {
		if opts.Database != "" {
			if _, err = s.dbs.Retrieve(opts.Database); err != nil {
				return err
			}
		}

		setBackupHeaders(w.Header(), time.Now())
		w.WriteHeader(http.StatusOK)
		return nil
	}

	// Copying the databases can take much longer than the write timeout.
	if err = setWriteDeadline(w, time.Now().Add(s.conf.Backup.GetTimeout())); err != nil {
		return err
	}

	var backup *store.Backup
	if backup, err = s.dbs.Backup(r.Context(), opts); err != nil {
		// The deadline may have passed, and the error still has to be written.
		if s.conf.WriteTimeout > 0 {
			if derr := setWriteDeadline(w, time.Now().Add(s.conf.WriteTimeout)); derr != nil {
				logger.Warn("could not extend the write deadline", logger.Err(derr))
			}
		}
		return err
	}
	defer backup.Close()

	setBackupHeaders(w.Header(), backup.Manifest.Created)
	out := &backupWriter{w: w, timeout: s.conf.WriteTimeout, deadline: backup.Deadline()}

	if _, err = backup.WriteTo(out); err != nil {
		// The status may have been sent, so the response is aborted instead of replying
		// with the error, which would end it as though it were complete.
		logger.Error("could not write the backup", logger.Err(err))
		panic(http.ErrAbortHandler)
	}
	return nil
}

// Returns the options of the backup that the query asks for.
func parseBackupOptions(query url.Values) (opts store.BackupOptions, err error) {
	opts.Database = query.Get("db")

	switch query.Get("history") {
	case "", api.BackupHistoryFull:
	case api.BackupHistoryNone:
		opts.NoHistory = true
	case api.BackupHistoryRestart:
		opts.RestartHistory = true
	default:
		return opts, errors.ValidationError(nil, errors.IncorrectField("history", "must be full, none, or restart"))
	}
	return opts, nil
}

// Sets the headers of a backup that was created at the time.
func setBackupHeaders(h http.Header, created time.Time) {
	name := "honudb-backup-" + created.UTC().Format("20060102T150405Z") + ".tar.gz"
	h.Set(render.ContentType, backupContentType)
	h.Set("Content-Disposition", `attachment; filename="`+name+`"`)
	h.Set("Cache-Control", "no-store")
}

// A backupWriter writes a backup to a response. Each write has the write timeout to
// finish, but no longer than the deadline of the backup.
type backupWriter struct {
	w        http.ResponseWriter
	timeout  time.Duration // the write timeout of the server, which may be zero
	deadline time.Time     // the deadline of the backup
}

func (b *backupWriter) Write(p []byte) (_ int, err error) {
	deadline := b.deadline
	if b.timeout > 0 {
		if stall := time.Now().Add(b.timeout); stall.Before(deadline) {
			deadline = stall
		}
	}

	if err = setWriteDeadline(b.w, deadline); err != nil {
		return 0, err
	}
	return b.w.Write(p)
}

// Sets the deadline for writing the response. A response writer that cannot set one,
// such as a test recorder, writes without it.
func setWriteDeadline(w http.ResponseWriter, deadline time.Time) error {
	if err := http.NewResponseController(w).SetWriteDeadline(deadline); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return err
	}
	return nil
}
