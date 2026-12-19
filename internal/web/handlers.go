package web

import (
	"io"
	"net/http"
)

// placeholderPage stands in until the shell and the Home page exist.
const placeholderPage = `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>tapeshelf</title>
</head>
<body>
<h1>tapeshelf</h1>
<p>The server is running. There are no screens yet.</p>
</body>
</html>
`

func index(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	io.WriteString(w, placeholderPage)
}

// healthz is the liveness check. It never requires authentication.
func healthz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	io.WriteString(w, `{"ok":true}`)
}
