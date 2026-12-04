package models

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTextArrayRoundTrip(t *testing.T) {
	in := TextArray{"bo", "la", `say "hi"`, `a,b`, `back\slash`, ""}
	v, err := in.Value()
	require.NoError(t, err)
	var out TextArray
	require.NoError(t, out.Scan(v))
	assert.Equal(t, in, out)
}

func TestTextArrayScan(t *testing.T) {
	var a TextArray
	require.NoError(t, a.Scan([]byte(`{ball,"soccer ball",toy}`)))
	assert.Equal(t, TextArray{"ball", "soccer ball", "toy"}, a)
	require.NoError(t, a.Scan("{}"))
	assert.Equal(t, TextArray{}, a)
	require.NoError(t, a.Scan(nil))
	assert.Equal(t, TextArray{}, a)
	assert.Error(t, a.Scan("nope"))
	assert.Error(t, a.Scan(42))
	b, _ := TextArray(nil).MarshalJSON()
	assert.Equal(t, "[]", string(b))
}
