package webserver

import (
	"errors"
	"net/http"

	"github.com/labstack/echo/v4"
)

// Lists API tokens without their secrets.
//
// Request: none
// Response: APIResponse{data: []APIToken}
func tokensListHandler(c echo.Context) error {
	tokens, err := getAPITokens()
	if err != nil {
		return c.JSONPretty(http.StatusInternalServerError, APIResponse{
			Code:    500,
			Message: "failed to load tokens: " + err.Error(),
		}, "  ")
	}
	if tokens == nil {
		tokens = []APIToken{}
	}
	return c.JSONPretty(http.StatusOK, APIResponse{
		Code:    0,
		Message: "ok",
		Data:    tokens,
	}, "  ")
}

// Creates an API token; the server generates its value.
//
// Request: JSON {name: string, role?: `user`|`admin`}
// Response: APIResponse{data: APIToken}
func tokensCreateHandler(c echo.Context) error {
	var req struct {
		Name string    `json:"name" example:"CI"`
		Role TokenRole `json:"role,omitempty"`
	}
	if err := c.Bind(&req); err != nil {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{
			Code:    400,
			Message: "invalid request body: " + err.Error(),
		}, "  ")
	}
	if req.Role == "" {
		req.Role = TokenRoleUser
	}
	created, err := createAPIToken(req.Name, req.Role)
	switch {
	case errors.Is(err, errTokenNameExists):
		return c.JSONPretty(http.StatusConflict, APIResponse{
			Code:    409,
			Message: "token name already exists",
		}, "  ")
	case err != nil:
		return c.JSONPretty(http.StatusBadRequest, APIResponse{
			Code:    400,
			Message: err.Error(),
		}, "  ")
	}
	return c.JSONPretty(http.StatusOK, APIResponse{
		Code:    0,
		Message: "ok",
		Data:    created,
	}, "  ")
}

// Deletes an API token by id.
//
// Request: none
// Response: APIResponse{code, message}
func tokensDeleteHandler(c echo.Context) error {
	if err := deleteAPIToken(c.Param("id")); err != nil {
		if errors.Is(err, errTokenNotFound) {
			return c.JSONPretty(http.StatusNotFound, APIResponse{
				Code:    404,
				Message: "token not found",
			}, "  ")
		}
		return c.JSONPretty(http.StatusInternalServerError, APIResponse{
			Code:    500,
			Message: "failed to delete token: " + err.Error(),
		}, "  ")
	}
	return c.JSONPretty(http.StatusOK, APIResponse{
		Code:    0,
		Message: "ok",
	}, "  ")
}
