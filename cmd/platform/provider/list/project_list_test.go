package list

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/devsy-org/devsy/pkg/platform/client"
	"github.com/stretchr/testify/require"
)

type projectListOutput struct {
	buffer bytes.Buffer
	writes int
}

func (o *projectListOutput) Write(p []byte) (int, error) {
	o.writes++
	return o.buffer.Write(p)
}

func TestWriteProjectList(t *testing.T) {
	result := struct {
		Name   string            `json:"name"`
		Count  int               `json:"count"`
		Items  []string          `json:"items"`
		Labels map[string]string `json:"labels"`
	}{Name: "example", Count: 2, Labels: map[string]string{}}
	fetchErr := errors.New("fetch failed")
	for _, tc := range []struct {
		name     string
		result   any
		fetchErr error
		checkErr func(*testing.T, error)
		line     string
		writes   int
	}{
		{
			name:     "success",
			result:   result,
			checkErr: func(t *testing.T, err error) { require.NoError(t, err) },
			line:     "{\"name\":\"example\",\"count\":2,\"items\":null,\"labels\":{}}\n",
			writes:   1,
		},
		{
			name:     "fetch error with value",
			result:   &result,
			fetchErr: fetchErr,
			checkErr: func(t *testing.T, err error) { require.ErrorIs(t, err, fetchErr) },
		},
		{
			name:   "marshal error",
			result: make(chan int),
			checkErr: func(t *testing.T, err error) {
				var unsupported *json.UnsupportedTypeError
				require.ErrorAs(t, err, &unsupported)
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			target := projectListTarget{name: "test-project"}
			fetch := func(gotCtx context.Context, _ client.Client, name string) (any, error) {
				require.True(t, gotCtx == ctx, "fetch received a different context")
				require.Equal(t, target.name, name)
				return tc.result, tc.fetchErr
			}

			var output projectListOutput
			tc.checkErr(t, writeProjectList(ctx, target, fetch, &output))
			require.Equal(t, tc.line, output.buffer.String())
			require.Equal(t, tc.writes, output.writes)
		})
	}
}
