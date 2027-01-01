package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store"
)

// A server started from a backup serves the data that it contains, and issues tokens
// although the backup has no signing seeds.
func TestServeRestoredBackup(t *testing.T) {
	srv, conf := newServer(t)
	db := testStore(t, srv)
	require.NoError(t, db.New(&metadata.Collection{Name: "turtles"}), "could not create the collection")

	meta := &metadata.Metadata{MIME: "text/plain"}
	require.NoError(t, db.Update(func(tx *store.Tx) error {
		c, err := tx.Collection("turtles")
		if err != nil {
			return err
		}
		return c.Create(meta, []byte("leatherback"))
	}), "could not create the object")

	backup, err := srv.dbs.Backup(context.Background(), store.BackupOptions{})
	require.NoError(t, err, "could not take the backup")
	defer backup.Close()

	var archive bytes.Buffer
	_, err = backup.WriteTo(&archive)
	require.NoError(t, err, "could not write the backup")

	conf.Store.DataDir = t.TempDir()
	_, err = store.Restore(context.Background(), &conf, &archive)
	require.NoError(t, err, "could not restore the backup")

	restored, err := New(&conf)
	require.NoError(t, err, "could not create a server from the backup")
	served := serve(t, restored)

	rep := postAuthenticate(t, restored, "/v1/db/"+testDatabase+"/authenticate", "application/json",
		&api.AuthenticateRequest{Username: conf.Auth.AdminUsername, Password: conf.Auth.AdminPassword})
	requireStatus(t, rep, http.StatusOK)

	reply := &api.AuthenticateReply{}
	require.NoError(t, json.NewDecoder(rep.Body).Decode(reply), "could not decode the reply")

	req, err := http.NewRequest(http.MethodGet, restored.URL()+"/v1/db/"+testDatabase+"/clct/turtles/obj/"+meta.ObjectID.String(), nil)
	require.NoError(t, err, "could not create the request")
	req.Header.Set("Authorization", "Bearer "+reply.Token)

	get, err := http.DefaultClient.Do(req)
	require.NoError(t, err, "could not send the request")
	defer get.Body.Close()
	requireStatus(t, get, http.StatusOK)
	require.Equal(t, "leatherback", string(readBody(t, get)), "expected the document from the backup")

	require.NoError(t, restored.Shutdown(context.Background()), "could not shut down the server")
	requireServeReturns(t, served)
}
