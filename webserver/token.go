package webserver

import (
	"errors"
	"net/http"

	"github.com/labstack/echo/v4"
)

// tokensListHandler handles GET /api/v1/tokens.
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

// tokensCreateHandler handles POST /api/v1/tokens. The server always generates
// the token value; clients choose the name and role.
func tokensCreateHandler(c echo.Context) error {
	var req struct {
		Name string    `json:"name"`
		Role TokenRole `json:"role"`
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

// tokensDeleteHandler handles DELETE /api/v1/tokens/:id.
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
