// Package searchindex is the client of the optional search index server
// (cmd/searchd), and defines the API the two speak.
package searchindex

// Criteria select messages. All terms must match; a term with white space
// is a phrase.
type Criteria struct {
	Text    []string `json:"text,omitempty"` // headers and body
	From    []string `json:"from,omitempty"`
	To      []string `json:"to,omitempty"` // To or Cc
	Subject []string `json:"subject,omitempty"`
	// Since and Before are Unix times compared with the message date:
	// Since is inclusive, Before exclusive. nil = no limit.
	Since  *int64 `json:"since,omitempty"`
	Before *int64 `json:"before,omitempty"`
	// Folder limits the search to one IMAP folder, as a path with "/"
	// between levels. "" = every message of the index, including those
	// outside the IMAP folders.
	Folder string `json:"folder,omitempty"`
}

// SearchRequest is the body of POST /v1/search.
type SearchRequest struct {
	Criteria
	Offset int `json:"offset"`
	Limit  int `json:"limit"`
}

// SearchResponse lists matches newest first.
type SearchResponse struct {
	Total    int       `json:"total"`
	Messages []Message `json:"messages"`
}

// Message is a message of the index.
type Message struct {
	ID        string   `json:"id"` // Message-ID without angle brackets
	Timestamp int64    `json:"timestamp"`
	Subject   string   `json:"subject"`
	From      string   `json:"from"`
	To        string   `json:"to"`
	Tags      []string `json:"tags"`
	Size      int64    `json:"size"`
	Folders   []Folder `json:"folders"`
}

// Folder is a folder holding a copy of a message.
type Folder struct {
	// Path is relative to the root of the IMAP folders if IMAP is set, else
	// to the mail root.
	Path string `json:"path"`
	IMAP bool   `json:"imap"`
}

// MatchRequest is the body of POST /v1/match: which of IDs match Criteria?
type MatchRequest struct {
	Criteria
	IDs []string `json:"ids"`
}

// MatchResponse lists the matching ones of the requested IDs.
type MatchResponse struct {
	IDs []string `json:"ids"`
}

// Status is the response of GET /v1/status.
type Status struct {
	// Newest is the date of the newest indexed message that is not dated in
	// the future (0 = empty index). Mail that arrived later is not indexed.
	Newest int64 `json:"newest"`
}

const (
	// MaxLimit bounds SearchRequest.Limit.
	MaxLimit = 200
	// MaxMatchIDs bounds MatchRequest.IDs.
	MaxMatchIDs = 200
	// CodeUnsearchable is the error code for terms the index cannot look up
	// (e.g. only punctuation).
	CodeUnsearchable = "UNSEARCHABLE"
)

// ValidMessageID reports whether id can be looked up: a non-empty line of
// reasonable length without control characters.
func ValidMessageID(id string) bool {
	if id == "" || len(id) > 998 {
		return false
	}
	for _, r := range id {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}
