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
