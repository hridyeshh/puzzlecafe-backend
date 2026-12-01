package types

import (
	"encoding/json"
	"net/http"
)

// WriteJSON writes v as JSON with the given status code.
func WriteJSON(w http.ResponseWriter, statusCode int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(statusCode)
	_ = json.NewEncoder(w).Encode(v)
}

// Me is the signed-in account and its settings, as GET and PATCH /me answer. (Signing in answers email and name only.)
type Me struct {
	Email        string   `json:"email"`
	Name         string   `json:"name"`
	Genres       []string `json:"genres"`
	TimeZone     string   `json:"timeZone"`
	MorningEmail bool     `json:"morningEmail"`
	EmailHour    int      `json:"emailHour"`
	Stickynotes  bool     `json:"stickynotes"`
}
