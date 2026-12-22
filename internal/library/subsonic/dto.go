package subsonic

import (
	"bytes"
	"encoding/json"
	"math"
	"strconv"
	"strings"
)

// flexString unmarshals a field that may arrive as EITHER a JSON string or a JSON
// array of strings, keeping the first value. OpenSubsonic returns multi-valued
// fields (notably song.isrc on Navidrome) as arrays, while classic Subsonic
// returns a plain string or omits the field — decoding an array into a plain
// `string` fails the whole response (502s every search / song listing).
type flexString string

func (s *flexString) UnmarshalJSON(data []byte) error {
	data = bytes.TrimSpace(data)
	if len(data) == 0 || string(data) == "null" {
		return nil
	}
	if data[0] == '[' {
		var arr []string
		if err := json.Unmarshal(data, &arr); err != nil {
			return err
		}
		if len(arr) > 0 {
			*s = flexString(arr[0])
		}
		return nil
	}
	var str string
	if err := json.Unmarshal(data, &str); err != nil {
		return err
	}
	*s = flexString(str)
	return nil
}

// flexFloat unmarshals a number that some servers send as a string ("-7.5 dB").
// Anything it can't read is left unset: an odd tag must not fail the response.
type flexFloat struct {
	v  float64
	ok bool
}

func (f *flexFloat) UnmarshalJSON(data []byte) error {
	s := strings.Trim(strings.TrimSpace(string(data)), `"`)
	if n := len(s); n >= 2 && strings.EqualFold(s[n-2:], "db") {
		s = s[:n-2]
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err == nil && !math.IsNaN(v) && !math.IsInf(v, 0) {
		f.v, f.ok = v, true
	}
	return nil
}

func (f flexFloat) ptr() *float64 {
	if !f.ok {
		return nil
	}
	v := f.v
	return &v
}

// replayGainDTO is the OpenSubsonic replayGain object.
type replayGainDTO struct {
	TrackGain flexFloat `json:"trackGain"`
	TrackPeak flexFloat `json:"trackPeak"`
	AlbumGain flexFloat `json:"albumGain"`
	AlbumPeak flexFloat `json:"albumPeak"`
}

// artistRefDTO is one entry of the OpenSubsonic artists/albumArtists lists.
type artistRefDTO struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// envelope wraps every Subsonic JSON response: {"subsonic-response": {...}}.
type envelope struct {
	Response subsonicResponse `json:"subsonic-response"`
}

type subsonicResponse struct {
	Status  string         `json:"status"`
	Version string         `json:"version"`
	Error   *subsonicError `json:"error,omitempty"`

	// Endpoint-specific payloads (only the one in use is populated).
	SearchResult3 *searchResult3  `json:"searchResult3,omitempty"`
	Artists       *artistsIndex   `json:"artists,omitempty"`
	Artist        *artistDetail   `json:"artist,omitempty"`
	Album         *albumDetail    `json:"album,omitempty"`
	AlbumList2    *albumList2     `json:"albumList2,omitempty"`
	Playlists     *playlistsList  `json:"playlists,omitempty"`
	Playlist      *playlistDetail `json:"playlist,omitempty"`
	ScanStatus    *scanStatusDTO  `json:"scanStatus,omitempty"`
	Song          *childDTO       `json:"song,omitempty"`
}

type subsonicError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type childDTO struct {
	ID          string     `json:"id"`
	Parent      string     `json:"parent"`
	Title       string     `json:"title"`
	Album       string     `json:"album"`
	AlbumID     string     `json:"albumId"`
	Artist      string     `json:"artist"`
	ArtistID    string     `json:"artistId"`
	CoverArt    string     `json:"coverArt"`
	Track       int        `json:"track"`
	DiscNumber  int        `json:"discNumber"`
	Duration    int        `json:"duration"` // seconds
	BitRate     int        `json:"bitRate"`
	Suffix      string     `json:"suffix"`
	ContentType string     `json:"contentType"`
	IsDir       bool       `json:"isDir"`
	Isrc        flexString `json:"isrc"` // OpenSubsonic: string OR array; empty on classic Subsonic
	Path        string     `json:"path"` // relative to the server's music folder; used for local waveform peaks
	Year        int        `json:"year"`
	Genre       string     `json:"genre"`
	Genres      []struct {
		Name string `json:"name"`
	} `json:"genres"` // OpenSubsonic: every genre tag; classic servers only send Genre
	Created string `json:"created"` // ISO-8601 time the file was added
	// OpenSubsonic extensions; absent on classic servers.
	ReplayGain         *replayGainDTO `json:"replayGain"`
	Artists            []artistRefDTO `json:"artists"`
	AlbumArtists       []artistRefDTO `json:"albumArtists"`
	DisplayAlbumArtist string         `json:"displayAlbumArtist"`
	Size               int64          `json:"size"` // bytes
}

type albumDTO struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	Artist    string     `json:"artist"`
	ArtistID  string     `json:"artistId"`
	CoverArt  string     `json:"coverArt"`
	Year      int        `json:"year"`
	SongCount int        `json:"songCount"`
	Duration  int        `json:"duration"` // seconds
	Song      []childDTO `json:"song"`
}

type artistDTO struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	CoverArt   string     `json:"coverArt"`
	AlbumCount int        `json:"albumCount"`
	Album      []albumDTO `json:"album"`
}

type searchResult3 struct {
	Artist []artistDTO `json:"artist"`
	Album  []albumDTO  `json:"album"`
	Song   []childDTO  `json:"song"`
}

type artistsIndex struct {
	Index []struct {
		Name   string      `json:"name"`
		Artist []artistDTO `json:"artist"`
	} `json:"index"`
}

type artistDetail struct {
	artistDTO
}

type albumDetail struct {
	albumDTO
}

type albumList2 struct {
	Album []albumDTO `json:"album"`
}

type playlistDTO struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	CoverArt  string     `json:"coverArt"`
	SongCount int        `json:"songCount"`
	Duration  int        `json:"duration"`
	Entry     []childDTO `json:"entry"`
}

type playlistsList struct {
	Playlist []playlistDTO `json:"playlist"`
}

type playlistDetail struct {
	playlistDTO
}

type scanStatusDTO struct {
	Scanning bool   `json:"scanning"`
	Count    int    `json:"count"`
	LastScan string `json:"lastScan"` // Navidrome extension
}
