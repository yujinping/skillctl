package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// gitRunner 负责调用 git，并维护 bare 镜像缓存。
// 同一个仓库的镜像操作由 repoLock 串行化（partial clone 的惰性取 blob
// 不能并发跑）；不同仓库之间可以并行。
type gitRunner struct {
	cacheDir string

	mu        sync.Mutex // 保护 repos / synced / tagsCache
	repos     map[string]*sync.Mutex
	synced    map[string]bool
	tagsCache map[string]map[string][]string
}

func newGitRunner() (*gitRunner, error) {
	dir := ""
	if env := os.Getenv("SKILLS_CACHE"); env != "" {
		dir = filepath.Join(env, "mirrors")
	} else {
		base, err := os.UserCacheDir()
		if err != nil {
			return nil, err
		}
		dir = filepath.Join(base, "skills", "mirrors")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		fallback := filepath.Join(os.TempDir(), "skills", "mirrors")
		if err2 := os.MkdirAll(fallback, 0o755); err2 != nil {
			return nil, fmt.Errorf("无法创建镜像缓存目录 %s: %v", dir, err)
		}
		fmt.Fprintf(os.Stderr, "提示: %s 不可写，镜像缓存放 %s\n", dir, fallback)
		dir = fallback
	}
	return &gitRunner{
		cacheDir:  dir,
		repos:     map[string]*sync.Mutex{},
		synced:    map[string]bool{},
		tagsCache: map[string]map[string][]string{},
	}, nil
}

func gitEnv() []string {
	return append(os.Environ(),
		"GIT_TERMINAL_PROMPT=0",
		"GIT_PAGER=cat",
		"LC_ALL=C",
	)
}

// runGit 执行 git，返回 trim 后的 stdout；失败时返回 stderr。
func runGit(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = gitEnv()
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("%s", msg)
	}
	return strings.TrimSpace(stdout.String()), nil
}

func (g *gitRunner) mirrorDir(repo string) string {
	sum := sha256.Sum256([]byte(repo))
	return filepath.Join(g.cacheDir, hex.EncodeToString(sum[:8])+".git")
}

// repoLock 返回仓库级互斥锁：同一仓库的 clone/fetch/archive 串行，
// 不同仓库互不阻塞。
func (g *gitRunner) repoLock(repo string) *sync.Mutex {
	g.mu.Lock()
	defer g.mu.Unlock()
	mu, ok := g.repos[repo]
	if !ok {
		mu = &sync.Mutex{}
		g.repos[repo] = mu
	}
	return mu
}

// ensureMirror 建立（或复用）bare 镜像，优先 blob 过滤以省流量。
func (g *gitRunner) ensureMirror(repo string) (string, error) {
	dir := g.mirrorDir(repo)
	if isDir(filepath.Join(dir, "objects")) && isFile(filepath.Join(dir, "HEAD")) {
		return dir, nil
	}
	if err := os.MkdirAll(g.cacheDir, 0o755); err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp(g.cacheDir, ".clone-")
	if err != nil {
		return "", err
	}
	_ = os.RemoveAll(tmp)
	if _, err := runGit("", "clone", "--bare", "--quiet", "--no-tags", "--filter=blob:none", repo, tmp); err != nil {
		_ = os.RemoveAll(tmp)
		if _, err2 := runGit("", "clone", "--bare", "--quiet", "--no-tags", repo, tmp); err2 != nil {
			return "", fmt.Errorf("克隆 %s 失败: %v", repo, err2)
		}
	}
	if err := os.Rename(tmp, dir); err != nil {
		_ = os.RemoveAll(tmp)
		if !isDir(dir) {
			return "", err
		}
	}
	return dir, nil
}

// sync 拉取所有分支与 tag（每个 repo 每次进程只拉一次）。
func (g *gitRunner) sync(repo string) (string, error) {
	mu := g.repoLock(repo)
	mu.Lock()
	defer mu.Unlock()
	return g.syncLocked(repo)
}

// syncLocked 与 sync 相同，但要求调用方已持有该 repo 的锁。
func (g *gitRunner) syncLocked(repo string) (string, error) {
	dir, err := g.ensureMirror(repo)
	if err != nil {
		return "", err
	}
	g.mu.Lock()
	done := g.synced[repo]
	g.mu.Unlock()
	if done {
		return dir, nil
	}
	_, ferr := runGit(dir, "fetch", "--quiet", "origin",
		"+refs/heads/*:refs/remotes/origin/*",
		"+refs/tags/*:refs/tags/*")
	if ferr != nil {
		_, ferr = runGit(dir, "fetch", "--quiet", "--no-tags", "origin",
			"+refs/heads/*:refs/remotes/origin/*")
	}
	if ferr != nil {
		return "", fmt.Errorf("拉取 %s 失败: %v", repo, ferr)
	}
	g.mu.Lock()
	g.synced[repo] = true
	g.mu.Unlock()
	return dir, nil
}

// lsRemote 解析 ref（分支 / tag / HEAD / 完整 SHA），返回 commit SHA。
func (g *gitRunner) lsRemote(repo, ref string) (sha, resolved string, err error) {
	if isHex40(ref) {
		return ref, "", nil
	}
	if ref == "" {
		ref = "main"
	}
	patterns := []string{"refs/heads/" + ref, "refs/tags/" + ref, "refs/tags/" + ref + "^{}"}
	if ref == "HEAD" {
		patterns = []string{"HEAD"}
	}
	out, err := runGit("", append([]string{"ls-remote", "--exit-code", repo}, patterns...)...)
	if err != nil {
		return "", "", fmt.Errorf("无法解析 %s@%s: %v", repo, ref, err)
	}
	found := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		found[f[1]] = f[0]
	}
	order := []string{"refs/tags/" + ref + "^{}", "refs/heads/" + ref, "refs/tags/" + ref, ref}
	for _, key := range order {
		if s, ok := found[key]; ok {
			return s, key, nil
		}
	}
	return "", "", fmt.Errorf("%s 中不存在 ref %q", repo, ref)
}

// tags 返回 commit SHA -> 标签列表。
func (g *gitRunner) tags(repo string) (map[string][]string, error) {
	mu := g.repoLock(repo)
	mu.Lock()
	defer mu.Unlock()
	g.mu.Lock()
	cached, ok := g.tagsCache[repo]
	g.mu.Unlock()
	if ok {
		return cached, nil
	}
	out, err := runGit("", "ls-remote", "--tags", repo)
	if err != nil {
		return nil, fmt.Errorf("读取 %s 的 tag 失败: %v", repo, err)
	}
	direct := map[string]string{}
	peeled := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		name := strings.TrimPrefix(f[1], "refs/tags/")
		if strings.HasSuffix(name, "^{}") {
			peeled[strings.TrimSuffix(name, "^{}")] = f[0]
		} else {
			direct[name] = f[0]
		}
	}
	res := map[string][]string{}
	for tag, sha := range direct {
		target := sha
		if p, ok := peeled[tag]; ok {
			target = p
		}
		res[target] = append(res[target], tag)
	}
	for sha := range res {
		sort.Strings(res[sha])
	}
	g.mu.Lock()
	g.tagsCache[repo] = res
	g.mu.Unlock()
	return res, nil
}

// archive 把 commit（或其子目录）导出为目录树。
func (g *gitRunner) archive(repo, commit, subPath, destDir string) error {
	mu := g.repoLock(repo)
	mu.Lock()
	defer mu.Unlock()
	dir, err := g.syncLocked(repo)
	if err != nil {
		return err
	}
	spec := commit
	if subPath != "" && subPath != "." {
		spec = commit + ":" + subPath
	}
	cmd := exec.Command("git", "-C", dir, "archive", "--format=tar", spec)
	cmd.Env = gitEnv()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return err
	}
	if err := extractTar(stdout, destDir); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return fmt.Errorf("导出 %s@%s 失败: %s", repo, commit, msg)
		}
		return fmt.Errorf("导出 %s@%s 失败: %w", repo, commit, err)
	}
	if err := cmd.Wait(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		if strings.Contains(msg, "not a valid object name") || strings.Contains(msg, "did not match") {
			return fmt.Errorf("导出 %s@%s 失败: 上游路径 %q 不存在（可能被改名或删除），可用 skills add --path <新目录> 重新登记", repo, commit, subPath)
		}
		return fmt.Errorf("导出 %s@%s 失败: %s", repo, commit, msg)
	}
	return nil
}

// show 读取某个 commit 下的单个文件内容。
func (g *gitRunner) show(repo, commit, subPath string) ([]byte, error) {
	mu := g.repoLock(repo)
	mu.Lock()
	defer mu.Unlock()
	dir, err := g.syncLocked(repo)
	if err != nil {
		return nil, err
	}
	out, err := runGit(dir, "show", commit+":"+subPath)
	if err != nil {
		return nil, fmt.Errorf("读取 %s@%s:%s 失败: %v", repo, commit, subPath, err)
	}
	return []byte(out), nil
}

// revCount 返回 from..to 之间的提交数。
func (g *gitRunner) revCount(repo, from, to, subPath string) (int, error) {
	mu := g.repoLock(repo)
	mu.Lock()
	defer mu.Unlock()
	dir, err := g.syncLocked(repo)
	if err != nil {
		return 0, err
	}
	args := []string{"rev-list", "--count", from + ".." + to}
	if subPath != "" && subPath != "." {
		args = append(args, "--", subPath)
	}
	out, err := runGit(dir, args...)
	if err != nil {
		return 0, err
	}
	n, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil {
		return 0, err
	}
	return n, nil
}

// pickTag 在多个 tag 中取字典序最后一个（v0.2.5 > v0.2.0）。
func pickTag(tags []string) string {
	if len(tags) == 0 {
		return ""
	}
	return tags[len(tags)-1]
}
