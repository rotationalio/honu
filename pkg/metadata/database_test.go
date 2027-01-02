package metadata_test

import (
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/index"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store/keys"
	"go.rtnl.ai/honu/pkg/store/lamport"
	"go.rtnl.ai/honu/pkg/store/object"
	"go.rtnl.ai/ulid"
	"go.rtnl.ai/x/region"
)

func TestDatabase(t *testing.T) {
	// Compute the static size of the Database struct
	var staticSize int
	staticSize += 16          // ID (ULID) is fixed length.
	staticSize += 1           // Length of Name
	staticSize += 1           // Version not nil bool
	staticSize += 16 + 16 + 1 // Owner, Group, and Permissions (ULIDs and uint8)
	staticSize += 2           // Length of ACL and WriteRegions lists
	staticSize += 2           // Encryption and Compression not nil bool
	staticSize += 1           // Flags
	staticSize += 2           // Created, and Modified (time.Time)

	// Create a test generic case and execute the tests
	testCase := &TestCase{
		Name:        "Database",
		Fixture:     "database.json",
		StaticSize:  staticSize,
		FixtureSize: 151,
		New:         func() TestObject { return &metadata.Database{} },
	}

	t.Run("StaticSize", testCase.TestStaticSize)
	t.Run("VariableSize", testCase.TestVariableSize)
	t.Run("Serialization", testCase.TestSerialization)
	t.Run("Binary", testCase.TestBinary)
	t.Run("Stream", testCase.TestStream)
	t.Run("Reuse", testCase.TestReuse)
}

// Checks that a database reports every invalid field at once, named by its path in the
// database, and that errors.Is reports the error of each field.
func TestDatabaseValidate(t *testing.T) {
	tests := []struct {
		name     string
		database *metadata.Database
		fields   []string
		errs     []error
	}{
		{"valid", &metadata.Database{Name: "reef"}, nil, nil},
		{"valid in another case", &metadata.Database{Name: "Reef"}, nil, nil},
		{"empty name", &metadata.Database{}, []string{"name"}, []error{errors.ErrEmptyName}},
		{"invalid name", &metadata.Database{Name: "coral reef"}, []string{"name"}, []error{errors.ErrNameChar}},
		{"reserved name", &metadata.Database{Name: "honu"}, []string{"name"}, []error{errors.ErrReservedName}},
		{"reserved name in another case", &metadata.Database{Name: "Honu"}, []string{"name"}, []error{errors.ErrReservedName}},
		{"valid encryption", &metadata.Database{Name: "reef", Encryption: &metadata.Encryption{SealingAlgorithm: metadata.HPKE_MLKEM768_X25519, EncryptionAlgorithm: metadata.AES256_GCM, SignatureAlgorithm: metadata.ML_DSA_44}}, nil, nil},
		{"misplaced encryption", &metadata.Database{Name: "reef", Encryption: &metadata.Encryption{SealingAlgorithm: metadata.AES256_GCM, EncryptionAlgorithm: metadata.AES256_GCM}},
			[]string{"encryption.sealing_algorithm"}, []error{errors.ErrSealingAlgorithm}},
		{"valid compression", &metadata.Database{Name: "reef", Compression: &metadata.Compression{Algorithm: metadata.ZSTD, Level: 19}}, nil, nil},
		{"compression level", &metadata.Database{Name: "reef", Compression: &metadata.Compression{Algorithm: metadata.BROTLI, Level: 12}},
			[]string{"compression.level"}, []error{errors.ErrCompressionLevel}},
		{"everything", &metadata.Database{Name: "1reef", Compression: &metadata.Compression{Algorithm: metadata.BROTLI, Level: 12}},
			[]string{"name", "compression.level"},
			[]error{errors.ErrNameDigitStart, errors.ErrCompressionLevel}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.database.Validate()
			if tc.fields == nil {
				require.NoError(t, err, "a valid database must not have validation errors")
				return
			}

			var verrs errors.ValidationErrors
			require.True(t, errors.As(err, &verrs), "an invalid database must return validation errors so that every field is reported")

			fields := make([]string, 0, len(verrs))
			for _, verr := range verrs {
				fields = append(fields, verr.Field)
			}
			require.Equal(t, tc.fields, fields, "every invalid field must be reported by its path in the database")

			for _, target := range tc.errs {
				require.ErrorIs(t, err, target, "errors.Is must report the error that the field was rejected with")
			}
		})
	}
}

func TestDatabaseCanonicalize(t *testing.T) {
	db := &metadata.Database{Name: "Cafe\u0301"}
	db.Canonicalize()
	require.Equal(t, "caf\u00e9", db.Name, "expected the database name to be normalized and lowercased")
	require.Equal(t, "caf\u00e9", db.String(), "expected a database to be described by its name")

	id := ulid.MakeSecure()
	require.Equal(t, id.String(), (&metadata.Database{ID: id}).String(), "expected a database without a name to be described by its ID")
}

// Dropping a database writes a tombstone version that keeps the identity of the
// database and clears its settings.
func TestDatabaseTombstone(t *testing.T) {
	created := time.Date(2026, time.December, 16, 12, 0, 0, 0, time.UTC)
	db := &metadata.Database{
		ID:           ulid.MakeSecure(),
		Name:         "reef",
		Version:      &metadata.Version{Scalar: lamport.Scalar{PID: 8, VID: 3}, Region: region.DEVELOPMENT, Created: created},
		Owner:        ulid.MakeSecure(),
		Group:        ulid.MakeSecure(),
		Permissions:  0o64,
		ACL:          []*metadata.AccessControl{{ClientID: ulid.MakeSecure(), Permissions: 1}},
		WriteRegions: metadata.RegionList{region.DEVELOPMENT},
		Encryption:   &metadata.Encryption{EncryptionAlgorithm: metadata.AES256_GCM},
		Compression:  &metadata.Compression{Algorithm: metadata.ZSTD},
		Flags:        0x01,
		Created:      created,
		Modified:     created,
	}
	orig := *db
	require.False(t, db.IsTombstone(), "expected a live database not to be a tombstone")

	db.Tombstone(lamport.PID(11), region.LKE_US_EAST_1A)
	require.True(t, db.IsTombstone(), "expected the database to be a tombstone")
	require.Equal(t, lamport.Scalar{PID: 11, VID: 4}, db.Version.Scalar, "expected the tombstone to be the next version")
	require.Equal(t, &orig.Version.Scalar, db.Version.Parent, "expected the tombstone to follow the latest version")
	require.Equal(t, region.LKE_US_EAST_1A, db.Version.Region, "expected the tombstone to be stamped with the region")
	require.Equal(t, db.Version.Created, db.Modified, "expected the modified time to be the time of the tombstone")

	require.Equal(t, orig.ID, db.ID, "expected the tombstone to keep the ID")
	require.Equal(t, orig.Name, db.Name, "expected the tombstone to keep the name")
	require.Equal(t, orig.Owner, db.Owner, "expected the tombstone to keep the owner")
	require.Equal(t, orig.Group, db.Group, "expected the tombstone to keep the group")
	require.Equal(t, orig.Created, db.Created, "expected the tombstone to keep the created time")

	require.Zero(t, db.Permissions, "expected the tombstone to clear the permissions")
	require.Nil(t, db.ACL, "expected the tombstone to clear the ACL")
	require.Nil(t, db.WriteRegions, "expected the tombstone to clear the write regions")
	require.Nil(t, db.Encryption, "expected the tombstone to clear the encryption")
	require.Nil(t, db.Compression, "expected the tombstone to clear the compression")
	require.Zero(t, db.Flags, "expected the tombstone to clear the flags")
}

var _ index.Document = (*metadata.Database)(nil)

func TestDatabaseIndexKeys(t *testing.T) {
	// The times are fixed and in UTC so that they round trip through lani.
	db := &metadata.Database{
		ID:       ulid.MustParse("01JZ8TZ0A1B2C3D4E5F6G7H8J9"),
		Name:     "reef",
		Owner:    ulid.MustParse("01JZ8V4X3B5N8R9T2K7M6P4Q1S"),
		Created:  time.Date(2026, 12, 21, 12, 0, 0, 5, time.UTC),
		Modified: time.Date(2026, 12, 22, 12, 0, 0, 7, time.UTC),
	}

	// The ACL and write regions are unsorted and have duplicates and a nil entry.
	first, second := ulid.MustParse("01JZ8TZ0A1B2C3D4E5F6G7H8J9"), ulid.MustParse("01JZ8V4X3B5N8R9T2K7M6P4Q1S")
	db.ACL = metadata.AccessList{
		{ClientID: second, Permissions: 4},
		nil,
		{ClientID: first, Permissions: 4},
		{ClientID: second, Permissions: 0},
	}
	db.WriteRegions = metadata.RegionList{region.GCP_US_EAST_1B, region.DEVELOPMENT, region.GCP_US_EAST_1B}

	regions := []keys.Index{keys.UIntIndex(uint64(region.GCP_US_EAST_1B)), keys.UIntIndex(uint64(region.DEVELOPMENT))}
	slices.SortFunc(regions, keys.Index.Compare)

	created, err := keys.TimeIndex(db.Created)
	require.NoError(t, err, "the created time must be in range")
	modified, err := keys.TimeIndex(db.Modified)
	require.NoError(t, err, "the modified time must be in range")

	// The group is zero, so it is null.
	tests := []struct {
		field     string
		fieldType metadata.FieldType
		expected  []keys.Index
	}{
		{"id", metadata.ULIDField, []keys.Index{keys.ULIDIndex(db.ID)}},
		{"name", metadata.StringField, []keys.Index{keys.StringIndex("reef")}},
		{"owner", metadata.ULIDField, []keys.Index{keys.ULIDIndex(db.Owner)}},
		{"group", metadata.ULIDField, []keys.Index{}},
		{"created", metadata.TimeField, []keys.Index{created}},
		{"modified", metadata.TimeField, []keys.Index{modified}},
		{"acl.client_id", metadata.ULIDField, []keys.Index{keys.ULIDIndex(first), keys.ULIDIndex(second)}},
		{"acl.permissions", metadata.UIntField, []keys.Index{keys.UIntIndex(0), keys.UIntIndex(4)}},
		{"write_regions", metadata.UIntField, regions},
		{"acl", metadata.StringField, []keys.Index{}},
		{"flags", metadata.UIntField, []keys.Index{}},
		{"Name", metadata.StringField, []keys.Index{}},
		{"name.first", metadata.StringField, []keys.Index{}},
	}

	data, err := object.MarshalSystem(db)
	require.NoError(t, err, "the database must marshal as a system object")
	decoded := &metadata.Database{}
	require.NoError(t, object.UnmarshalSystem(data, decoded), "the database must unmarshal from a system object")

	for _, tc := range tests {
		t.Run(tc.field, func(t *testing.T) {
			field := &metadata.Field{Name: tc.field, Type: tc.fieldType}

			indexes, err := db.IndexKeys(field)
			require.NoError(t, err, "the field must be indexable")
			require.Equal(t, tc.expected, indexes, "the keys must be those of the field's value")

			indexes, err = decoded.IndexKeys(field)
			require.NoError(t, err, "the decoded field must be indexable")
			require.Equal(t, tc.expected, indexes, "the keys must not change in a round trip")
		})
	}

	t.Run("empty lists", func(t *testing.T) {
		empty := &metadata.Database{}
		for _, name := range []string{"acl.client_id", "acl.permissions", "write_regions"} {
			indexes, err := empty.IndexKeys(&metadata.Field{Name: name, Type: metadata.UIntField})
			require.NoError(t, err, "an empty list has no values to reject")
			require.Empty(t, indexes, "%s of an empty database has no keys", name)
		}
	})

	t.Run("type mismatch", func(t *testing.T) {
		_, err := db.IndexKeys(&metadata.Field{Name: "name", Type: metadata.IntField})
		require.ErrorIs(t, err, metadata.ErrValueType, "a name cannot be indexed as a number")
	})
}
