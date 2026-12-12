package httpx

import (
	_ "embed"
	"fmt"
	"net/http"
	"strings"
)

// offlinePage is offline.html.twig rendered as the prod ErrorHandler renders
// it (app/bundles/CoreBundle/ErrorHandler/ErrorHandler.php lines 445-500)
// with the default paths (asset_prefix empty, base '/', media 'media', assets
// 'app/assets'). It is byte-identical to the PHP output.
//
//go:embed testdata/offline_prod.html
var offlinePage []byte

// offlineJSON is the prod AJAX body of ErrorHandler::generateResponse
// (ErrorHandler.php lines 406-440).
const offlineJSON = `{"errors":[{"message":"The site is currently offline due to encountering an error. If the problem persists, please contact the system administrator. System administrators, check server logs for errors.","code":500,"type":null}]}`

// badRequestJSON is the prod body of ExceptionController::showAction for a
// 400 on an API, OAuth or JSON request
// (app/bundles/CoreBundle/Controller/ExceptionController.php lines 30-64,
// message mautic.core.error.generic).
const badRequestJSON = `{"errors":[{"message":"Looks like I encountered an error (error #400). If I do it again, please report me to the system administrator!","code":400,"type":null}]}`

// panicError carries a recovered panic value and its stack to the log.
type panicError struct {
	value any
	stack []byte
}

func (e *panicError) Error() string { return fmt.Sprintf("panic: %v", e.value) }

// wantsJSONError is the $isAjax test of ErrorHandler::generateResponse
// (ErrorHandler.php lines 406-407).
func wantsJSONError(r *http.Request) bool {
	xrw, _ := phpHeader(r, "X-Requested-With")
	accept, _ := phpHeader(r, "Accept")
	return xrw == "XMLHttpRequest" || accept == "application/json"
}

// Error logs err and writes the PHP prod 500 response: the JSON error body
// for AJAX and "Accept: application/json" requests, else the offline page.
// It drops the headers that the handler set, as a new PHP Response does.
// The body never holds err. When the response header is already sent, it
// only logs.
func Error(w http.ResponseWriter, r *http.Request, err error) {
	attrs := []any{"error", err}
	if pe, ok := err.(*panicError); ok {
		attrs = append(attrs, "stack", string(pe.stack))
	}
	Logger(r).Error("request failed", attrs...)

	if headerStarted(r) {
		return
	}
	resetResponse(w, r)
	h := w.Header()
	h.Set("Cache-Control", "no-cache, private")
	if wantsJSONError(r) {
		h.Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(offlineJSON))
		return
	}
	h.Set("Content-Type", "text/html; charset=UTF-8")
	w.WriteHeader(http.StatusInternalServerError)
	_, _ = w.Write(offlinePage)
}

// requestError writes the PHP prod response for a Symfony
// RequestExceptionInterface (bad or untrusted Host, conflicting forwarded
// headers). The ExceptionController gives a 400 JSON body for API, OAuth
// and JSON requests. For other requests its error template fails before a
// session exists, so the ErrorHandler writes the 500 offline response; this
// was checked on the PHP reference app.
func requestError(w http.ResponseWriter, r *http.Request, err error) {
	uri := r.RequestURI
	if uri == "" {
		uri = r.URL.RequestURI()
	}
	accept, _ := phpHeader(r, "Accept")
	if !strings.Contains(uri, "/oauth") && !strings.Contains(uri, "/api") && !strings.Contains(accept, "application/json") {
		Error(w, r, err)
		return
	}
	Logger(r).Warn("bad request", "error", err)
	h := w.Header()
	h.Set("Cache-Control", "no-cache, private")
	h.Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusBadRequest)
	_, _ = w.Write([]byte(badRequestJSON))
}
