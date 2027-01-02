---
title: Users
weight: 7
---

Administrators can manage the users who authenticate with a replica with these methods, which work whether or not the client's DSN names a database:

| Method | Does |
| ------ | ---- |
| `ListUsers(ctx)` | Lists the users in ID order. |
| `CreateUser(ctx, request)` | Creates a user; 409 if the username is taken. |
| `RetrieveUser(ctx, user, opts...)` | Retrieves a user, optionally only if it has changed (see [Conditional retrieves](/user-guide/go/objects/#conditional-retrieves)). |
| `DeleteUser(ctx, user)` | Deletes a user; 409 for the last user. |
| `ChangePassword(ctx, user, password)` | Sets a user's password, without asking for the current one. |

The `user` argument is a user's ID or username. The [authentication](/architecture/auth/#users) page lists the rules for usernames and passwords.

For example, add a user and later change their password:

```go
admin, err := client.New("honu://admin:correct%20horse@honu.example.com?tlsmode=verify")
if err != nil {
	return err
}

user, err := admin.CreateUser(ctx, &api.CreateUserRequest{
	Username: "ada",
	Password: os.Getenv("ADA_PASSWORD"),
})
if err != nil {
	return err
}

_, err = admin.ChangePassword(ctx, user.Username, os.Getenv("ADA_NEW_PASSWORD"))
```

When a client changes the password of the user it authenticates as, it uses the new password from then on. Any other client of that user needs a new DSN with the new password. Tokens issued before the change are accepted until they expire.
