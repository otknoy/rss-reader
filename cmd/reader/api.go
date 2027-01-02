package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log"
	"mime"
	"net/http"
	"strconv"
)

func (a *application) setArticleFavorite(w http.ResponseWriter, r *http.Request) {
	rawID := r.PathValue("id")
	id, err := strconv.ParseInt(rawID, 10, 64)
	if err != nil || id < 1 || strconv.FormatInt(id, 10) != rawID {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "記事IDが不正です。")
		return
	}

	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "JSONを指定してください。")
		return
	}

	decoder := json.NewDecoder(r.Body)
	var body map[string]json.RawMessage
	if err := decoder.Decode(&body); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "入力が不正です。")
		return
	}
	var favorite *bool
	if err := json.Unmarshal(body["favorite"], &favorite); err != nil || favorite == nil || decoder.Decode(new(json.RawMessage)) != io.EOF {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "favoriteには真偽値を指定してください。")
		return
	}

	err = a.articles.SetState(r.Context(), id, "favorite", *favorite)
	if errors.Is(err, sql.ErrNoRows) {
		writeAPIError(w, http.StatusNotFound, "article_not_found", "記事が見つかりません。")
		return
	}
	if err != nil {
		log.Printf("set article favorite: %v", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "お気に入りを更新できませんでした。")
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func writeAPIError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(map[string]map[string]string{
		"error": {"code": code, "message": message},
	}); err != nil {
		log.Printf("write API error: %v", err)
	}
}
