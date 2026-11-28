package host

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"mika/internal/protocol"
)

var (
	githubFileWrite = regexp.MustCompile(`^mcp__github__(push_files|create_or_update_file|delete_file)_[0-9a-f]{12}$`)
	githubCommitSHA = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

type githubChangeRange struct {
	repository string
	branch     string
	first      string
	last       string
	commits    int
}

type githubChangeCounts struct {
	Files     int `json:"files"`
	Additions int `json:"additions"`
	Deletions int `json:"deletions"`
}

func (s *Server) taskChanges(w http.ResponseWriter, r *http.Request) {
	task, ok := s.task(w, r)
	if !ok {
		return
	}
	if task.Mode != taskModeCode {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if !s.allowCodeMode(w, task.UserID, task.Mode) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	change, err := recentGitHubChanges(ctx, filepath.Join(s.workspace(task.ID), ".mika", "events.jsonl"), task.Repository)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "无法读取文件更改统计"})
		return
	}
	var counts githubChangeCounts
	if change.last != "" {
		counts, err = s.githubChangeStats(r.WithContext(ctx), change)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "无法读取 GitHub 文件更改统计"})
			return
		}
	}
	writeJSON(w, http.StatusOK, counts)
}

// Show the last turn that wrote files to the current project. When a turn
// touched multiple branches, use its most recently modified branch.
func recentGitHubChanges(ctx context.Context, path, repository string) (githubChangeRange, error) {
	var change githubChangeRange
	var result protocol.Event
	seen := make(map[string]bool)
	for before := int64(-1); ; {
		if err := ctx.Err(); err != nil {
			return change, err
		}
		page, err := protocol.ReadJSONLPage(path, before, historyPageTurns)
		if err != nil {
			return change, err
		}
		for i := len(page.Events) - 1; i >= 0; i-- {
			event := page.Events[i]
			switch event.Type {
			case protocol.TypeUser:
				if change.last != "" {
					return change, nil
				}
				result = protocol.Event{}
			case protocol.TypeToolResult:
				result = event
			case protocol.TypeToolCall:
				// Code writes run serially, with a matching tool result before
				// the next call. A skipped or failed write does not count.
				if result.Name == event.Name && result.OK != nil && *result.OK && githubFileWrite.MatchString(event.Name) {
					repo, branch, sha := githubWriteCommit(event.Input, result.Output)
					if sha != "" && (repository == "" || strings.EqualFold(repo, repository)) {
						if change.last == "" {
							change = githubChangeRange{repository: repo, branch: branch, last: sha}
						}
						if strings.EqualFold(repo, change.repository) && branch == change.branch && !seen[sha] {
							seen[sha] = true
							change.first = sha
							change.commits++
						}
					}
				}
				result = protocol.Event{}
			}
		}
		if page.Before == "" {
			return change, nil
		}
		before, err = strconv.ParseInt(page.Before, 10, 64)
		if err != nil {
			return change, err
		}
	}
}

func githubWriteCommit(input, output string) (repository, branch, sha string) {
	var args struct{ Owner, Repo, Branch string }
	if json.Unmarshal([]byte(input), &args) != nil {
		return "", "", ""
	}
	repository = args.Owner + "/" + args.Repo
	if !repositoryName.MatchString(repository) || args.Repo == "." || args.Repo == ".." || args.Branch == "" {
		return "", "", ""
	}
	// The MCP client may append a second, structured copy of the result.
	var response struct {
		Commit struct{ SHA string }
		Object struct{ SHA string }
	}
	if json.NewDecoder(strings.NewReader(output)).Decode(&response) != nil {
		return "", "", ""
	}
	sha = response.Commit.SHA
	if sha == "" {
		sha = response.Object.SHA
	}
	if !githubCommitSHA.MatchString(sha) {
		return "", "", ""
	}
	return repository, strings.TrimPrefix(args.Branch, "refs/heads/"), sha
}

type githubFileStats struct {
	Additions int
	Deletions int
}

func (s *Server) githubChangeStats(r *http.Request, change githubChangeRange) (githubChangeCounts, error) {
	var counts githubChangeCounts
	repoPath := "/repos/" + change.repository
	var commit struct {
		Parents []struct{ SHA string }
		Files   []githubFileStats
		Stats   githubFileStats
	}
	_, err := s.repositoryRequest(r, repoPath+"/commits/"+change.first+"?per_page=100", &commit)
	if err != nil {
		return counts, err
	}
	if change.first == change.last {
		counts = githubChangeCounts{len(commit.Files), commit.Stats.Additions, commit.Stats.Deletions}
		// GitHub paginates the changed files of a single large commit.
		for page := 2; page <= 30 && len(commit.Files) == 100; page++ {
			commit.Files = nil
			_, err = s.repositoryRequest(r, repoPath+"/commits/"+change.first+"?per_page=100&page="+strconv.Itoa(page), &commit)
			if err != nil {
				return githubChangeCounts{}, err
			}
			counts.Files += len(commit.Files)
		}
		if counts.Files == 3000 {
			return githubChangeCounts{}, errors.New("commit file list may be incomplete")
		}
		return counts, nil
	}
	if len(commit.Parents) != 1 || !githubCommitSHA.MatchString(commit.Parents[0].SHA) {
		return counts, errors.New("commit range has no single base")
	}
	var comparison struct {
		Status       string
		TotalCommits int `json:"total_commits"`
		Files        []githubFileStats
	}
	_, err = s.repositoryRequest(r, repoPath+"/compare/"+commit.Parents[0].SHA+"..."+change.last+"?per_page=1", &comparison)
	if err != nil {
		return counts, err
	}
	if comparison.Status != "ahead" || comparison.TotalCommits != change.commits || len(comparison.Files) >= 300 {
		return counts, errors.New("comparison does not provide a complete file list")
	}
	counts.Files = len(comparison.Files)
	for _, file := range comparison.Files {
		counts.Additions += file.Additions
		counts.Deletions += file.Deletions
	}
	return counts, nil
}
