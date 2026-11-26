// Package lyrics parses plugin LRC and timed-line lyrics for Subsonic/OpenSubsonic responses.
// Adapted from egoist/mygo-music (AGPL-3.0) on 2026-11-24.
package lyrics

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"gosonic/internal/music"
)

// Line is a single timed lyric line with an optional aligned translation.
type Line struct {
	At          time.Duration
	End         time.Duration
	Text        string
	Translation string
}

var lrcTime = regexp.MustCompile(`\[(\d+):(\d+)(?:[.:](\d+))?\]`)

func parseLRC(lrc string) []Line {
	var out []Line
	for _, raw := range strings.Split(lrc, "\n") {
		times := lrcTime.FindAllStringSubmatchIndex(raw, -1)
		if len(times) == 0 {
			continue
		}
		text := strings.TrimSpace(raw[times[len(times)-1][1]:])
		for _, m := range times {
			min, _ := strconv.Atoi(raw[m[2]:m[3]])
			sec, _ := strconv.Atoi(raw[m[4]:m[5]])
			var frac time.Duration
			if m[6] >= 0 {
				f := raw[m[6]:m[7]]
				n, _ := strconv.Atoi(f)
				frac = time.Duration(n) * time.Second
				for range len(f) {
					frac /= 10
				}
			}
			at := time.Duration(min)*time.Minute + time.Duration(sec)*time.Second + frac
			out = append(out, Line{At: at, Text: text})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At < out[j].At })
	return out
}

// FromSource normalizes either timed lines or LRC returned by a plugin into sorted lines.
func FromSource(l *music.Lyrics) []Line {
	if l == nil {
		return nil
	}
	if len(l.Lines) == 0 {
		return Build(l.LRC, l.Translation)
	}
	ms := func(n int64) time.Duration { return time.Duration(n) * time.Millisecond }
	out := make([]Line, 0, len(l.Lines))
	for _, sl := range l.Lines {
		text := strings.TrimSpace(sl.Text)
		if text == "" {
			var b strings.Builder
			for _, w := range sl.Words {
				b.WriteString(w.Text)
			}
			text = strings.TrimSpace(b.String())
		}
		if text == "" {
			continue
		}
		out = append(out, Line{
			At:          ms(sl.Start),
			End:         ms(sl.End),
			Text:        text,
			Translation: sl.Translation,
		})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At < out[j].At })
	return out
}

// Build parses LRC text and aligns an optional LRC translation by nearest timestamp.
func Build(lrc, translation string) []Line {
	var lines []Line
	for _, l := range parseLRC(lrc) {
		if l.Text != "" {
			lines = append(lines, l)
		}
	}
	for _, t := range parseLRC(translation) {
		if t.Text == "" {
			continue
		}
		best, bestGap := -1, 1500*time.Millisecond
		for i := range lines {
			gap := lines[i].At - t.At
			if gap < 0 {
				gap = -gap
			}
			if gap < bestGap {
				best, bestGap = i, gap
			}
		}
		if best >= 0 && lines[best].Translation == "" {
			lines[best].Translation = t.Text
		}
	}
	return lines
}

// Lang detects Japanese lyrics by presence of kana; returns "" otherwise.
func Lang(lines []Line) string {
	for _, l := range lines {
		for _, r := range l.Text {
			if unicode.In(r, unicode.Hiragana, unicode.Katakana) && r != 'ー' && r != '・' {
				return "ja"
			}
		}
	}
	return ""
}
