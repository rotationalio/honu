package client

import (
	"context"
	"net/http"
	"net/url"

	"go.rtnl.ai/honu/pkg/api/v1"
)

const usersEP = "/v1/users"

// The user methods are for an administrator to manage the users that can authenticate
// with the replica. A user is identified by its ID or its username. Like the database
// methods, they work whether or not the DSN of the client names a database. No reply has
// a password or its hash.

// ListUsers returns every user that has not been deleted, in ID order.
func (s *APIv1) ListUsers(ctx context.Context) (out []*api.User, err error) {
	var req *http.Request
	if req, err = s.NewRequest(ctx, http.MethodGet, usersEP, nil, nil); err != nil {
		return nil, err
	}

	list := &frameList[api.User, *api.User]{}
	if _, err = s.Do(req, list, true); err != nil {
		return nil, err
	}
	return *list, nil
}

// CreateUser creates a user with the username and password and returns it. The error is
// a 409 *errors.StatusError if the username is taken, and a 400 that lists the invalid
// fields if the username or password is not valid.
func (s *APIv1) CreateUser(ctx context.Context, in *api.CreateUserRequest) (out *api.User, err error) {
	out = &api.User{}
	if err = s.Create(ctx, usersEP, in, out); err != nil {
		return nil, err
	}
	return out, nil
}

// RetrieveUser returns the user with the ID or username. The error is a 404
// *errors.StatusError if the user does not exist, and ErrNotModified if the IfNoneMatch
// option matches its ETag.
func (s *APIv1) RetrieveUser(ctx context.Context, user string, opts ...RequestOption) (out *api.User, err error) {
	out = &api.User{}
	if err = s.Retrieve(ctx, userPath(user), out, opts...); err != nil {
		return nil, err
	}
	return out, nil
}

// DeleteUser deletes the user with the ID or username. The error is a 404
// *errors.StatusError if the user does not exist, and a 409 for the last user.
func (s *APIv1) DeleteUser(ctx context.Context, user string) error {
	return s.Delete(ctx, userPath(user))
}

// ChangePassword sets the password of the user with the ID or username and returns the
// user. If the user is the one that the client authenticates as, the client uses the new
// password from then on; other clients of that user must be given it. The error is a 404
// *errors.StatusError if the user does not exist, and a 400 if the password is not valid.
func (s *APIv1) ChangePassword(ctx context.Context, user, password string) (out *api.User, err error) {
	out = &api.User{}
	if err = s.Update(ctx, userPath(user)+"/password", &api.ChangePasswordRequest{Password: password}, out); err != nil {
		return nil, err
	}

	if s.session != nil {
		s.session.changePassword(out.Username, password)
	}
	return out, nil
}

// Returns the path of the user with the ID or username.
func userPath(user string) string {
	return usersEP + "/" + url.PathEscape(user)
}
