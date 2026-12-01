package platform

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	storagev1 "github.com/devsy-org/api/pkg/apis/storage/v1"
	"github.com/stretchr/testify/require"
	kerrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/rest"
)

const (
	deleteUserName    = "test-user"
	deleteUserPath    = "/apis/storage.devsy.sh/v1/users/" + deleteUserName
	getUserRequest    = "GET " + deleteUserPath
	putUserRequest    = "PUT " + deleteUserPath
	deleteUserRequest = "DELETE " + deleteUserPath
)

type userResponse struct {
	code int
	body string
}

type userAPIServer struct {
	mu         sync.Mutex
	responses  []userResponse
	requests   []string
	finalizers [][]string
	decodeErr  error
}

func (s *userAPIServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, r.Method+" "+r.URL.Path)
	if r.Method == http.MethodPut {
		var body storagev1.User
		s.decodeErr = json.NewDecoder(r.Body).Decode(&body)
		s.finalizers = append(s.finalizers, body.Finalizers)
	}
	if len(s.responses) == 0 {
		http.Error(w, "unexpected request", http.StatusInternalServerError)
		return
	}
	response := s.responses[0]
	s.responses = s.responses[1:]
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(response.code)
	_, _ = fmt.Fprint(w, response.body)
}

func userObject(version string, finalizers bool) userResponse {
	list := ""
	if finalizers {
		list = `,"finalizers":["test.finalizer"]`
	}
	return userResponse{
		http.StatusOK,
		fmt.Sprintf(
			`{"apiVersion":"storage.devsy.sh/v1","kind":"User","metadata":{"name":"%s","resourceVersion":"%s"%s}}`,
			deleteUserName,
			version,
			list,
		),
	}
}

func userStatus(code int, reason string) userResponse {
	return userResponse{
		code,
		fmt.Sprintf(
			`{"apiVersion":"v1","kind":"Status","status":"Failure","reason":"%s","code":%d}`,
			reason,
			code,
		),
	}
}

type deleteUserCase struct {
	name       string
	responses  []userResponse
	requests   []string
	putCount   int
	errorCheck func(error) bool
}

func deleteUserCases() []deleteUserCase {
	ok := userObject("1", false)
	finalized := userObject("1", true)
	notFound := userStatus(http.StatusNotFound, "NotFound")
	forbidden := userStatus(http.StatusForbidden, "Forbidden")
	internal := userStatus(http.StatusInternalServerError, "InternalError")
	conflict := userStatus(http.StatusConflict, "Conflict")
	return []deleteUserCase{
		{"get not found", []userResponse{notFound}, []string{getUserRequest}, 0, nil},
		{"get forbidden", []userResponse{forbidden}, []string{getUserRequest}, 0, nil},
		{"get internal error", []userResponse{internal}, []string{getUserRequest}, 0, nil},
		{
			"no finalizers",
			[]userResponse{ok, ok},
			[]string{getUserRequest, deleteUserRequest},
			0,
			nil,
		},
		{
			"clear finalizers",
			[]userResponse{finalized, ok, ok},
			[]string{getUserRequest, putUserRequest, deleteUserRequest},
			1, nil,
		},
		{
			"conflict refetch",
			[]userResponse{finalized, conflict, userObject("2", true), ok, ok},
			[]string{
				getUserRequest,
				putUserRequest,
				getUserRequest,
				putUserRequest,
				deleteUserRequest,
			},
			2,
			nil,
		},
		{
			"update forbidden",
			[]userResponse{finalized, forbidden},
			[]string{getUserRequest, putUserRequest},
			1, kerrors.IsForbidden,
		},
		{
			"delete not found",
			[]userResponse{ok, notFound},
			[]string{getUserRequest, deleteUserRequest},
			0,
			nil,
		},
		{
			"delete forbidden",
			[]userResponse{ok, forbidden},
			[]string{getUserRequest, deleteUserRequest},
			0, kerrors.IsForbidden,
		},
	}
}

func TestDeleteUser(t *testing.T) {
	for _, tt := range deleteUserCases() {
		t.Run(tt.name, func(t *testing.T) {
			api := &userAPIServer{responses: append([]userResponse(nil), tt.responses...)}
			server := httptest.NewServer(api)
			t.Cleanup(server.Close)

			err := deleteUser(t.Context(), &rest.Config{Host: server.URL}, deleteUserName)
			if tt.errorCheck == nil {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
				require.True(t, tt.errorCheck(err), "unexpected error: %v", err)
			}
			api.mu.Lock()
			defer api.mu.Unlock()
			require.NoError(t, api.decodeErr)
			require.Equal(t, tt.requests, api.requests)
			require.Empty(t, api.responses)
			require.Len(t, api.finalizers, tt.putCount)
			for _, finalizers := range api.finalizers {
				require.Empty(t, finalizers)
			}
		})
	}
}
