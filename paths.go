package olostep

import (
	"context"
	"net/http"
	"net/url"
	"strings"
)

// validatePath accepts an absolute path on the client's origin, with no
// traversal and no control characters at any level of percent-encoding. The caller controls the
// route; the client does not check the IDs inside it.
func validatePath(path string) error {
	if !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") || strings.ContainsAny(path, "\\?#") || hasControlCharacter(path) {
		return invalid("path must be an own-origin absolute path; supply query separately")
	}
	decoded := path
	for round := 0; round < maxPathDecodeRounds; round++ {
		if hasDotSegment(decoded) {
			return invalid("path traversal is not allowed")
		}
		if strings.HasPrefix(decoded, "//") || strings.ContainsAny(decoded, "\\") || hasControlCharacter(decoded) {
			return invalid("unsafe path")
		}
		next, err := url.PathUnescape(decoded)
		if err != nil {
			return invalid("invalid path escaping")
		}
		if next == decoded {
			return nil
		}
		decoded = next
	}
	return invalid("excessively nested path escaping")
}

func hasDotSegment(path string) bool {
	for _, segment := range strings.Split(strings.ReplaceAll(path, "\\", "/"), "/") {
		if segment == "." || segment == ".." {
			return true
		}
	}
	return false
}

// pathChangingCharacters can change the meaning of a path when a proxy or
// a server decodes it: separators, query and fragment marks, the escape
// character, and the path parameter mark.
const pathChangingCharacters = "/\\?#%;"

// checkID refuses a resource ID that could change the request path, before
// any escaping.
func checkID(id string) error {
	if id == "" || id == "." || id == ".." || strings.ContainsAny(id, pathChangingCharacters) || hasControlCharacter(id) {
		return invalid("resource ID must be nonempty, must not be . or .., and must not contain /, \\, ?, #, %, ;, or control characters")
	}
	return nil
}

func hasControlCharacter(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0
}

// resourcePath builds /v1/{collection}/{id} for a checked ID.
func resourcePath(collection, id string) (string, error) {
	if err := checkID(id); err != nil {
		return "", err
	}
	return apiPrefix + collection + "/" + url.PathEscape(id), nil
}

func getResource(ctx context.Context, c *Client, collection, id string, required []field) (*APIResponse[Resource], error) {
	path, err := resourcePath(collection, id)
	if err != nil {
		return nil, err
	}
	return request[Resource](ctx, c, call{method: http.MethodGet, path: path, required: required})
}
