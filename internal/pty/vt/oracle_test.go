package vt

import (
	"bufio"
	"encoding/hex"
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

type oracleStep struct {
	Op    string `json:"op"`
	Hex   string `json:"hex"`
	Rows  uint16 `json:"rows"`
	Cols  uint16 `json:"cols"`
	Lines int    `json:"lines"`
}
type oracleCase struct {
	Name    string       `json:"name"`
	Rows    uint16       `json:"rows"`
	Cols    uint16       `json:"cols"`
	History int          `json:"history"`
	Take    int          `json:"take"`
	Steps   []oracleStep `json:"steps"`
}
type oracleModel struct {
	Size         [2]uint16 `json:"size"`
	Cursor       [2]uint16 `json:"cursor"`
	Contents     string    `json:"contents"`
	Rows         []string  `json:"rows"`
	Wrapped      []bool    `json:"wrapped"`
	StateHex     string    `json:"state_hex"`
	ContentsHex  string    `json:"contents_hex"`
	HistoryHex   string    `json:"history_hex"`
	HistoryStats [2]int    `json:"history_stats"`
	Cap          int       `json:"cap"`
	ModesHex     string    `json:"modes_hex"`
	AttrsHex     string    `json:"attrs_hex"`
	SnapshotHex  string    `json:"snapshot_hex"`
}

func TestPinnedSourceOracle(t *testing.T) {
	file, err := os.Open("testdata/source-fixtures.jsonl")
	if err != nil {
		t.Fatal("coordinator must generate fixtures with pinned Rust oracle:", err)
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 65536), 8<<20)
	count := 0
	for scanner.Scan() {
		var fixture struct {
			Case   oracleCase  `json:"case"`
			Expect oracleModel `json:"expect"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &fixture); err != nil {
			t.Fatal(err)
		}
		count++
		t.Run(fixture.Case.Name, func(t *testing.T) {
			c := fixture.Case
			p := New(c.Rows, c.Cols, c.History)
			for _, step := range c.Steps {
				switch step.Op {
				case "feed":
					data, err := hex.DecodeString(step.Hex)
					if err != nil {
						t.Fatal(err)
					}
					p.Process(data)
				case "resize":
					p.Resize(step.Rows, step.Cols)
				case "cap":
					p.SetHistoryCap(step.Lines)
				default:
					t.Fatal("unknown operation", step.Op)
				}
			}
			screen := p.Capture()
			rows, cols := screen.Size()
			r, col := screen.CursorPosition()
			history, cells := screen.HistoryStats()
			wrapped := make([]bool, rows)
			for i := range wrapped {
				wrapped[i] = screen.RowWrapped(uint16(i))
			}
			got := oracleModel{Size: [2]uint16{rows, cols}, Cursor: [2]uint16{r, col}, Contents: screen.Contents(), Rows: screen.Rows(), Wrapped: wrapped, StateHex: hex.EncodeToString(screen.StateFormatted()), ContentsHex: hex.EncodeToString(screen.ContentsFormatted()), HistoryHex: hex.EncodeToString(screen.HistoryFormatted(c.Take)), HistoryStats: [2]int{history, cells}, Cap: screen.HistoryCap(), ModesHex: hex.EncodeToString(screen.InputModeFormatted()), AttrsHex: hex.EncodeToString(screen.AttributesFormatted()), SnapshotHex: hex.EncodeToString(screen.Snapshot(c.Take))}
			if !reflect.DeepEqual(got, fixture.Expect) {
				actual, _ := json.MarshalIndent(got, "", "  ")
				expected, _ := json.MarshalIndent(fixture.Expect, "", "  ")
				t.Fatalf("source mismatch\nwant %s\n got %s", expected, actual)
			}
			// A capture must own visible state and retain immutable history even as
			// the live parser changes; exact formatter bytes from the capture persist.
			before := hex.EncodeToString(screen.Snapshot(c.Take))
			p.Process([]byte("\x1b[2J\x1b[Hchanged"))
			p.Resize(3, 7)
			p.SetHistoryCap(1)
			if after := hex.EncodeToString(screen.Snapshot(c.Take)); after != before {
				t.Fatal("capture mutated after live parser changes")
			}
		})
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	if count < 40 {
		t.Fatalf("incomplete source fixture inventory: %d", count)
	}
}

// Source vt100 uses UnicodeWidthChar per rune (not a grapheme-width estimate).
// Compare all Unicode code points against the pinned Rust dependency oracle.
func TestPinnedSourceUnicodeWidth(t *testing.T) {
	data, err := os.ReadFile("testdata/source-width-ranges.json")
	if err != nil {
		t.Fatal("coordinator must generate pinned Unicode width ranges:", err)
	}
	var ranges [][3]int
	if err := json.Unmarshal(data, &ranges); err != nil {
		t.Fatal(err)
	}
	next := 0
	for _, span := range ranges {
		if span[0] != next || span[1] < span[0] {
			t.Fatal("non-contiguous width ranges", span)
		}
		for cp := span[0]; cp <= span[1]; cp++ {
			if width := RuneWidth(rune(cp)); width != span[2] {
				t.Fatalf("U+%04X width=%d; pinned source=%d", cp, width, span[2])
			}
		}
		next = span[1] + 1
	}
	if next != 0x110000 {
		t.Fatalf("incomplete Unicode oracle: %x", next)
	}
}
