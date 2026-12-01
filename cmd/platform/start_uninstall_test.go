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
	versions   []string
	decodeErr  error
}

func (s *userAPIServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, r.Method+" "+r.URL.Path)
	if r.Method == http.MethodPut {
		var body storagev1.User
		err := json.NewDecoder(r.Body).Decode(&body)
		if s.decodeErr == nil {
			s.decodeErr = err
		}
		s.finalizers = append(s.finalizers, body.Finalizers)
		s.versions = append(s.versions, body.ResourceVersion)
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
	versions   []string
	errorCheck func(error) bool
}

func deleteUserCases() []deleteUserCase {
	ok := userObject("1", false)
	notFound := userStatus(http.StatusNotFound, "NotFound")
	forbidden := userStatus(http.StatusForbidden, "Forbidden")
	internal := userStatus(http.StatusInternalServerError, "InternalError")
	cases := []deleteUserCase{
		{
			name:      "get not found",
			responses: []userResponse{notFound},
			requests:  []string{getUserRequest},
		},
		{
			name:      "get forbidden",
			responses: []userResponse{forbidden},
			requests:  []string{getUserRequest},
		},
		{
			name:      "get internal error",
			responses: []userResponse{internal},
			requests:  []string{getUserRequest},
		},
		{
			name: "no finalizers", responses: []userResponse{ok, ok},
			requests: []string{getUserRequest, deleteUserRequest},
		},
		{
			name: "delete not found", responses: []userResponse{ok, notFound},
			requests: []string{getUserRequest, deleteUserRequest},
		},
		{
			name: "delete forbidden", responses: []userResponse{ok, forbidden},
			requests: []string{getUserRequest, deleteUserRequest}, errorCheck: kerrors.IsForbidden,
		},
	}
	return append(cases, deleteUserUpdateCases()...)
}

func deleteUserUpdateCases() []deleteUserCase {
	ok := userObject("1", false)
	finalized := userObject("1", true)
	conflict := userStatus(http.StatusConflict, "Conflict")
	forbidden := userStatus(http.StatusForbidden, "Forbidden")
	return []deleteUserCase{
		{
			name:      "clear finalizers",
			responses: []userResponse{finalized, ok, ok},
			requests: []string{
				getUserRequest,
				putUserRequest,
				deleteUserRequest,
			},
			versions: []string{"1"},
		},
		{
			name:      "conflict refetch",
			responses: []userResponse{finalized, conflict, userObject("2", true), ok, ok},
			requests: []string{
				getUserRequest,
				putUserRequest,
				getUserRequest,
				putUserRequest,
				deleteUserRequest,
			},
			versions: []string{"1", "2"},
		},
		{
			name: "update forbidden", responses: []userResponse{finalized, forbidden},
			requests: []string{getUserRequest, putUserRequest}, versions: []string{"1"},
			errorCheck: kerrors.IsForbidden,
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
				require.IsType(t, &kerrors.StatusError{}, err)
				require.True(t, tt.errorCheck(err), "unexpected error: %v", err)
			}
			api.mu.Lock()
			defer api.mu.Unlock()
			require.NoError(t, api.decodeErr)
			require.Equal(t, tt.requests, api.requests)
			require.Empty(t, api.responses)
			require.Equal(t, tt.versions, api.versions)
			require.Len(t, api.finalizers, len(tt.versions))
			for _, finalizers := range api.finalizers {
				require.Empty(t, finalizers)
			}
		})
	}
}
