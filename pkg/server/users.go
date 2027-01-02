package server

import (
	"net/http"

	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/auth/users"
	"go.rtnl.ai/honu/pkg/mime"
	"go.rtnl.ai/honu/pkg/server/render"
	"go.rtnl.ai/ulid"
)

// The user routes manage the users that can authenticate to the replica. Like every
// route outside of a database, they need the management token, and any user with one can
// manage every user until permissions are enforced. No reply has a password or its hash.
// The user in a path is named by ID or by username (see lookupUser).

// ListUsers writes every user that has not been deleted, in ID order: a JSON or msgpack
// array, or a stream of lani frames.
func (s *Server) ListUsers(w http.ResponseWriter, r *http.Request) (err error) {
	var found []*users.User
	if found, err = s.dbs.System().Users(); err != nil {
		return err
	}

	// An empty list is rendered as an empty JSON array rather than null.
	out := make([]*api.User, 0, len(found))
	for _, user := range found {
		out = append(out, userReply(user))
	}
	return render.Negotiate(r).Render(http.StatusOK, w, render.Frames[*api.User](out))
}

// CreateUser creates a user with the username and password in the request body. The
// reply is 201 with the user and its ETag, 409 if the username is taken, and 400 if the
// username or password is not valid.
func (s *Server) CreateUser(w http.ResponseWriter, r *http.Request) (err error) {
	in := &api.CreateUserRequest{}
	if err = mime.Bind(w, r, in); err != nil {
		return err
	}

	if err = in.Validate(); err != nil {
		return err
	}

	var user *users.User
	if user, err = s.dbs.System().CreateUser(r.Context(), in.Username, in.Password); err != nil {
		return err
	}

	setUserHeaders(w.Header(), user)
	return render.Negotiate(r).Render(http.StatusCreated, w, userReply(user))
}

// RetrieveUser writes the user in the path with its ETag, or 304 with no body if
// If-None-Match matches the ETag. The reply is 404 if the user does not exist or has
// been deleted.
func (s *Server) RetrieveUser(w http.ResponseWriter, r *http.Request) (err error) {
	var user *users.User
	if user, err = s.lookupUser(r); err != nil {
		return err
	}

	setUserHeaders(w.Header(), user)
	if notModified(w, r) {
		return nil
	}
	return render.Negotiate(r).Render(http.StatusOK, w, userReply(user))
}

// DeleteUser deletes the user in the path, which ends the access of its tokens. A user
// can delete itself. The reply is 204 with no body, 404 if the user does not exist or
// has been deleted, or 409 for the last user.
func (s *Server) DeleteUser(w http.ResponseWriter, r *http.Request) (err error) {
	var user *users.User
	if user, err = s.lookupUser(r); err != nil {
		return err
	}

	if err = s.dbs.System().DeleteUser(user.ID); err != nil {
		return err
	}

	w.WriteHeader(http.StatusNoContent)
	return nil
}

// ChangePassword sets the password of the user in the path to the one in the request
// body. The current password is not asked for, and tokens issued before the change stay
// valid until they expire. The reply is 200 with the user and its new ETag, 404 if the
// user does not exist or has been deleted, and 400 if the password is not valid.
func (s *Server) ChangePassword(w http.ResponseWriter, r *http.Request) (err error) {
	in := &api.ChangePasswordRequest{}
	if err = mime.Bind(w, r, in); err != nil {
		return err
	}

	if err = in.Validate(); err != nil {
		return err
	}

	var user *users.User
	if user, err = s.lookupUser(r); err != nil {
		return err
	}

	if user, err = s.dbs.System().ChangePassword(r.Context(), user.ID, in.Password); err != nil {
		return err
	}

	setUserHeaders(w.Header(), user)
	return render.Negotiate(r).Render(http.StatusOK, w, userReply(user))
}

// Returns the user named by the user path value of the request, which is the ID of the
// user if it is a ULID and otherwise its username. A username cannot be a ULID (see
// users.ValidateUsername).
func (s *Server) lookupUser(r *http.Request) (*users.User, error) {
	identifier := r.PathValue("user")

	// ParseStrict is needed: Parse accepts any string of the length of a ULID.
	if id, err := ulid.ParseStrict(identifier); err == nil {
		return s.dbs.System().RetrieveUser(id)
	}
	return s.dbs.System().RetrieveUser(identifier)
}

// Returns the user as it is sent to clients, without the password hash.
func userReply(user *users.User) *api.User {
	return &api.User{
		ID:       user.ID,
		Username: user.Username,
		Created:  user.Created,
		Modified: user.Modified,
	}
}

// Sets the ETag of the user, the version of its record.
func setUserHeaders(header http.Header, user *users.User) {
	if user.Version != nil {
		header.Set(headerETag, user.Version.Scalar.ETag())
	}
}
