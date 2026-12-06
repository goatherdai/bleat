package store

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
)

// ImportResult summarises one import run.
type ImportResult struct {
	Imported int
	Skipped  int
}

// ImportJSONL reads a bd JSONL export and writes one file per issue, keeping
// ids verbatim. Precomputed counts are dropped because the decoder ignores
// them; dep types and labels are normalized.
func (s *Store) ImportJSONL(r io.Reader) (ImportResult, error) {
	var res ImportResult
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 1<<20), 16<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var i Issue
		if err := json.Unmarshal([]byte(line), &i); err != nil {
			return res, fmt.Errorf("decode jsonl line %d: %w", res.Imported+res.Skipped+1, err)
		}
		if strings.TrimSpace(i.ID) == "" {
			res.Skipped++
			continue
		}
		i.ID = strings.TrimSpace(i.ID)
		i.Normalize()
		if err := s.Save(&i); err != nil {
			return res, err
		}
		res.Imported++
	}
	if err := sc.Err(); err != nil {
		return res, err
	}
	return res, nil
}

// ImportFile imports a JSONL file ("-" means stdin).
func (s *Store) ImportFile(path string, stdin io.Reader) (ImportResult, error) {
	if path == "" || path == "-" {
		return s.ImportJSONL(stdin)
	}
	f, err := os.Open(path)
	if err != nil {
		return ImportResult{}, err
	}
	defer f.Close()
	return s.ImportJSONL(f)
}

// ExportJSONL writes every issue as one JSON line, sorted by id.
func (s *Store) ExportJSONL(w io.Writer) (int, error) {
	issues, err := s.LoadAll()
	if err != nil {
		return 0, err
	}
	sort.Slice(issues, func(a, b int) bool { return issues[a].ID < issues[b].ID })
	bw := bufio.NewWriter(w)
	n := 0
	for _, i := range issues {
		if _, err := bw.Write(ExportBytes(i)); err != nil {
			return n, err
		}
		if err := bw.WriteByte('\n'); err != nil {
			return n, err
		}
		n++
	}
	return n, bw.Flush()
}
