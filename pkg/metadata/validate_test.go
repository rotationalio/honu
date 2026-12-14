package metadata_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/metadata"
)

// Checks that a collection reports every invalid field at once, named by its path in
// the collection, and that errors.Is reports the error of each field.
func TestCollectionValidate(t *testing.T) {
	field := func(name string, ft metadata.FieldType) *metadata.Field {
		return &metadata.Field{Name: name, Type: ft}
	}

	tag := &metadata.Index{Name: "tag", Type: metadata.UNIQUE, Field: field("tag", metadata.StringField)}

	tests := []struct {
		name       string
		collection *metadata.Collection
		fields     []string
		errs       []error
	}{
		{"valid", &metadata.Collection{Name: "turtles", Indexes: []*metadata.Index{tag}}, nil, nil},
		{"empty name", &metadata.Collection{}, []string{"name"}, []error{errors.ErrEmptyName}},
		{"invalid name", &metadata.Collection{Name: "sea turtles"}, []string{"name"}, []error{errors.ErrNameChar}},
		{"nil index", &metadata.Collection{Name: "turtles", Indexes: []*metadata.Index{nil}}, []string{"indexes[0]"}, []error{errors.ErrIndexField}},
		{"duplicate index", &metadata.Collection{Name: "turtles", Indexes: []*metadata.Index{tag, tag}}, []string{"indexes[1].name"}, []error{errors.ErrDuplicateIndex}},
		{"invalid index", &metadata.Collection{Name: "turtles", Indexes: []*metadata.Index{tag, {Type: metadata.VECTOR}}},
			[]string{"indexes[1].name", "indexes[1].type", "indexes[1].field"},
			[]error{errors.ErrEmptyName, errors.ErrIndexType, errors.ErrIndexField}},
		{"valid encryption", &metadata.Collection{Name: "turtles", Encryption: &metadata.Encryption{SealingAlgorithm: metadata.HPKE_MLKEM768_X25519, EncryptionAlgorithm: metadata.AES256_GCM, SignatureAlgorithm: metadata.ML_DSA_44}}, nil, nil},
		{"misplaced encryption", &metadata.Collection{Name: "turtles", Encryption: &metadata.Encryption{SealingAlgorithm: metadata.AES256_GCM, EncryptionAlgorithm: metadata.AES256_GCM}},
			[]string{"encryption.sealing_algorithm"}, []error{errors.ErrSealingAlgorithm}},
		{"valid compression", &metadata.Collection{Name: "turtles", Compression: &metadata.Compression{Algorithm: metadata.ZSTD, Level: 19}}, nil, nil},
		{"compression level", &metadata.Collection{Name: "turtles", Compression: &metadata.Compression{Algorithm: metadata.BROTLI, Level: 12}},
			[]string{"compression.level"}, []error{errors.ErrCompressionLevel}},
		{"everything", &metadata.Collection{Name: "1turtle", Indexes: []*metadata.Index{nil, {Name: "tag", Type: metadata.INDEX, Field: field("a..b", metadata.StringField)}}},
			[]string{"name", "indexes[0]", "indexes[1].field"},
			[]error{errors.ErrNameDigitStart, errors.ErrIndexField}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.collection.Validate()
			if tc.fields == nil {
				require.NoError(t, err, "a valid collection must not have validation errors")
				return
			}

			var verrs errors.ValidationErrors
			require.True(t, errors.As(err, &verrs), "an invalid collection must return validation errors so that every field is reported")

			fields := make([]string, 0, len(verrs))
			for _, verr := range verrs {
				fields = append(fields, verr.Field)
			}
			require.Equal(t, tc.fields, fields, "every invalid field must be reported by its path in the collection")

			for _, target := range tc.errs {
				require.ErrorIs(t, err, target, "errors.Is must report the error that the field was rejected with")
			}
		})
	}
}

// Checks that an index reports each of its invalid fields.
func TestIndexValidate(t *testing.T) {
	tests := []struct {
		name   string
		index  *metadata.Index
		fields []string
	}{
		{"unique", &metadata.Index{Name: "tag", Type: metadata.UNIQUE, Field: &metadata.Field{Name: "tag", Type: metadata.StringField}}, nil},
		{"nested field", &metadata.Index{Name: "country", Type: metadata.INDEX, Field: &metadata.Field{Name: "sightings.country", Type: metadata.StringField}}, nil},
		{"no field", &metadata.Index{Name: "tag", Type: metadata.INDEX}, []string{"field"}},
		{"empty field name", &metadata.Index{Name: "tag", Type: metadata.INDEX, Field: &metadata.Field{Type: metadata.IntField}}, []string{"field"}},
		{"trailing dot", &metadata.Index{Name: "tag", Type: metadata.INDEX, Field: &metadata.Field{Name: "a.", Type: metadata.IntField}}, []string{"field"}},
		{"unknown field type", &metadata.Index{Name: "tag", Type: metadata.INDEX, Field: &metadata.Field{Name: "a"}}, []string{"field"}},
		{"vector field", &metadata.Index{Name: "tag", Type: metadata.INDEX, Field: &metadata.Field{Name: "a", Type: metadata.VectorField}}, []string{"field"}},
		{"foreign key", &metadata.Index{Name: "tag", Type: metadata.FOREIGN_KEY, Field: &metadata.Field{Name: "a", Type: metadata.ULIDField}}, []string{"type"}},
		{"all", &metadata.Index{Name: "by tag"}, []string{"name", "type", "field"}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.index.Validate()
			if tc.fields == nil {
				require.NoError(t, err, "a valid index must not have validation errors")
				return
			}

			var verrs errors.ValidationErrors
			require.True(t, errors.As(err, &verrs), "an invalid index must return validation errors")

			fields := make([]string, 0, len(verrs))
			for _, verr := range verrs {
				fields = append(fields, verr.Field)
			}
			require.Equal(t, tc.fields, fields, "every invalid field of the index must be reported")
		})
	}
}

// Checks that each algorithm field of an encryption accepts PLAINTEXT and the
// algorithms of its own role, and rejects unknown algorithms and those of other roles.
func TestEncryptionValidate(t *testing.T) {
	tests := []struct {
		name       string
		encryption *metadata.Encryption
		fields     []string
		errs       []error
	}{
		{"plaintext", &metadata.Encryption{}, nil, nil},
		{"classical", &metadata.Encryption{SealingAlgorithm: metadata.RSA_OAEP_SHA512, EncryptionAlgorithm: metadata.AES256_GCM, SignatureAlgorithm: metadata.HMAC_SHA256}, nil, nil},
		{"post-quantum", &metadata.Encryption{SealingAlgorithm: metadata.HPKE_MLKEM1024, EncryptionAlgorithm: metadata.XCHACHA20_POLY1305, SignatureAlgorithm: metadata.ML_DSA_87}, nil, nil},
		{"encryption only", &metadata.Encryption{EncryptionAlgorithm: metadata.CHACHA20_POLY1305}, nil, nil},
		{"signature as sealing", &metadata.Encryption{SealingAlgorithm: metadata.ED25519, EncryptionAlgorithm: metadata.AES128_GCM},
			[]string{"sealing_algorithm"}, []error{errors.ErrSealingAlgorithm}},
		{"sealing as encryption", &metadata.Encryption{EncryptionAlgorithm: metadata.HPKE_X25519},
			[]string{"encryption_algorithm"}, []error{errors.ErrEncryptionAlgorithm}},
		{"encryption as signature", &metadata.Encryption{EncryptionAlgorithm: metadata.AES256_GCM, SignatureAlgorithm: metadata.AES256_GCM},
			[]string{"signature_algorithm"}, []error{errors.ErrSignatureAlgorithm}},
		{"unknown codes", &metadata.Encryption{SealingAlgorithm: 50, EncryptionAlgorithm: 150, SignatureAlgorithm: 250},
			[]string{"sealing_algorithm", "encryption_algorithm", "signature_algorithm"},
			[]error{errors.ErrSealingAlgorithm, errors.ErrEncryptionAlgorithm, errors.ErrSignatureAlgorithm}},
		{"all rotated", &metadata.Encryption{SealingAlgorithm: metadata.ML_DSA_65, EncryptionAlgorithm: metadata.RSA_OAEP_SHA256, SignatureAlgorithm: metadata.AES192_GCM},
			[]string{"sealing_algorithm", "encryption_algorithm", "signature_algorithm"},
			[]error{errors.ErrSealingAlgorithm, errors.ErrEncryptionAlgorithm, errors.ErrSignatureAlgorithm}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.encryption.Validate()
			if tc.fields == nil {
				require.NoError(t, err, "the algorithms of each role must be valid in their own fields")
				return
			}

			var verrs errors.ValidationErrors
			require.True(t, errors.As(err, &verrs), "an invalid encryption must return validation errors so that every field is reported")

			fields := make([]string, 0, len(verrs))
			for _, verr := range verrs {
				fields = append(fields, verr.Field)
			}
			require.Equal(t, tc.fields, fields, "every field with an algorithm of another role must be reported")

			for _, target := range tc.errs {
				require.ErrorIs(t, err, target, "errors.Is must report the error of each rejected field")
			}
		})
	}
}

// Checks that a compression accepts the levels at the edges of its algorithm's range,
// and rejects an unknown algorithm or a level just outside the range.
func TestCompressionValidate(t *testing.T) {
	tests := []struct {
		alg      metadata.CompressionAlgorithm
		min, max int64
	}{
		{metadata.None, 0, 0},
		{metadata.GZIP, -2, 9},
		{metadata.COMPRESS, 0, 0},
		{metadata.DEFLATE, -2, 9},
		{metadata.BROTLI, 0, 11},
		{metadata.ZLIB, -2, 9},
		{metadata.ZSTD, 0, 22},
		{metadata.LZ4, 0, 9},
		{metadata.SNAPPY, 0, 0},
		{metadata.XZ, 0, 9},
	}

	for _, tc := range tests {
		t.Run(tc.alg.String(), func(t *testing.T) {
			for _, level := range []int64{tc.min, tc.max} {
				err := (&metadata.Compression{Algorithm: tc.alg, Level: level}).Validate()
				require.NoError(t, err, "level %d must be valid for %s", level, tc.alg)
			}

			for _, level := range []int64{tc.min - 1, tc.max + 1} {
				err := (&metadata.Compression{Algorithm: tc.alg, Level: level}).Validate()
				require.ErrorIs(t, err, errors.ErrCompressionLevel, "level %d must be out of range for %s", level, tc.alg)

				var verrs errors.ValidationErrors
				require.True(t, errors.As(err, &verrs), "an invalid level must return validation errors")
				require.Len(t, verrs, 1, "only the level must be reported")
				require.Equal(t, "level", verrs[0].Field, "the level field must be reported")
			}
		})
	}

	t.Run("Message", func(t *testing.T) {
		err := (&metadata.Compression{Algorithm: metadata.GZIP, Level: 10}).Validate()
		require.ErrorContains(t, err, "the level of GZIP must be from -2 to 9", "the error must tell the client the valid levels")

		err = (&metadata.Compression{Algorithm: metadata.SNAPPY, Level: 1}).Validate()
		require.ErrorContains(t, err, "the level of SNAPPY must be 0", "an algorithm without levels must say the level is 0")
	})

	t.Run("UnknownAlgorithm", func(t *testing.T) {
		err := (&metadata.Compression{Algorithm: 10}).Validate()
		require.ErrorIs(t, err, errors.ErrCompressionAlgorithm, "an unknown algorithm code must be rejected")

		var verrs errors.ValidationErrors
		require.True(t, errors.As(err, &verrs), "an unknown algorithm must return validation errors")
		require.Len(t, verrs, 1, "the level of an unknown algorithm cannot be checked, so only the algorithm is reported")
		require.Equal(t, "algorithm", verrs[0].Field, "the algorithm field must be reported")
	})
}
