// Package provider defines optional capability interfaces for music providers.
package provider

import (
	"strconv"

	"github.com/cliamp/provider-zvuk/playlist"
)

// Entry pairs a display name with a key and provider implementation.
type Entry struct {
	Key      string
	Name     string
	Provider playlist.Provider
}

// ArtistInfo describes an artist in a provider's catalog.
type ArtistInfo struct {
	ID         string
	Name       string
	AlbumCount int
}

// AlbumInfo describes an album in a provider's catalog.
type AlbumInfo struct {
	ID         string
	Name       string
	Artist     string
	ArtistID   string
	Year       int
	TrackCount int
	Genre      string
	Restricted bool
}

// GenreInfo describes a provider category and whether it is pinned as a favorite.
type GenreInfo struct {
	ID       string
	Name     string
	Group    string
	Favorite bool
}

// SortType describes one sort option for album listing.
type SortType struct {
	ID    string
	Label string
}

// YearFromDate extracts the year from a "YYYY-MM-DD" (or bare "YYYY") date string.
func YearFromDate(date string) int {
	if len(date) < 4 {
		return 0
	}
	y, err := strconv.Atoi(date[:4])
	if err != nil {
		return 0
	}
	return y
}

const (
	MetaZvukID = "zvuk.id"
)
