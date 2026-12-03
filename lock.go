package main

import (
	"archive/tar"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const (
	lockFileName = "skills.lock.json"
	lockVersion  = 2
)

var nameRe = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

// Entry 是一个被管理的技能：vendor 在仓库里存副本，registry 从官方仓库直拉，
// builtin 是技能仓库自己的 skills/<name>。
type Entry struct {
	Name       string `json:"name"`
	Source     string `json:"source,omitempty"` // ""/"vendor" | "registry" | "builtin"
	Repo       string `json:"repo,omitempty"`
	Ref        string `json:"ref,omitempty"`
	Commit     string `json:"commit,omitempty"`
	Tag        string `json:"tag,omitempty"`
	Path       string `json:"path"`
	TreeHash   string `json:"tree_hash"`
	VendoredAt string `json:"vendored_at,omitempty"`
	SyncedAt   string `json:"synced_at,omitempty"`
}

func (e Entry) remote() bool  { return e.Source == "registry" }
func (e Entry) builtin() bool { return e.Source == "builtin" }
func (e Entry) vendor() bool  { return e.Source == "" || e.Source == "vendor" }

// Lock 是入库的版本清单。
type Lock struct {
	Version int     `json:"version"`
	Skills  []Entry `json:"skills"`
}

func loadLock(path string) (*Lock, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return &Lock{Version: lockVersion}, nil
		}
		return nil, err
	}
	return parseLock(b, path)
}

func parseLock(b []byte, path string) (*Lock, error) {
	var l Lock
	if err := json.Unmarshal(b, &l); err != nil {
		return nil, fmt.Errorf("解析 %s 失败: %w", path, err)
	}
	if l.Version == 0 {
		l.Version = lockVersion
	}
	if l.Version > lockVersion {
		return nil, fmt.Errorf("%s: lock 版本 %d 高于本程序支持的 %d，请升级 skills", path, l.Version, lockVersion)
	}
	if err := l.validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &l, nil
}

func (l *Lock) validate() error {
	seen := map[string]bool{}
	for _, e := range l.Skills {
		if e.Name == "" {
			return fmt.Errorf("存在空技能名")
		}
		if !nameRe.MatchString(e.Name) {
			return fmt.Errorf("技能名 %q 不合法（只允许小写字母、数字、连字符）", e.Name)
		}
		if seen[e.Name] {
			return fmt.Errorf("技能 %q 重复", e.Name)
		}
		seen[e.Name] = true
		switch e.Source {
		case "", "vendor", "registry", "builtin":
		default:
			return fmt.Errorf("%s: source %q 不合法（vendor / registry / builtin）", e.Name, e.Source)
		}
		if e.Path == "" {
			return fmt.Errorf("%s: path 为空", e.Name)
		}
		if e.TreeHash == "" {
			return fmt.Errorf("%s: tree_hash 为空", e.Name)
		}
		if e.builtin() {
			if e.Repo != "" || e.Ref != "" || e.Commit != "" {
				return fmt.Errorf("%s: builtin 条目不应带 repo/ref/commit", e.Name)
			}
			continue
		}
		if e.Repo == "" {
			return fmt.Errorf("%s: repo 为空", e.Name)
		}
		if e.Ref == "" {
			return fmt.Errorf("%s: ref 为空", e.Name)
		}
		if !isHex40(e.Commit) {
			return fmt.Errorf("%s: commit %q 不是完整 40 位 SHA", e.Name, e.Commit)
		}
	}
	return nil
}

func (l *Lock) sort() {
	sort.Slice(l.Skills, func(i, j int) bool { return l.Skills[i].Name < l.Skills[j].Name })
}

func (l *Lock) find(name string) (int, bool) {
	for i := range l.Skills {
		if l.Skills[i].Name == name {
			return i, true
		}
	}
	return -1, false
}

// remove 从 lock 里移除某个技能，返回是否真的移除。
func (l *Lock) remove(name string) bool {
	kept := l.Skills[:0]
	removed := false
	for _, e := range l.Skills {
		if e.Name == name {
			removed = true
			continue
		}
		kept = append(kept, e)
	}
	if removed {
		l.Skills = kept
	}
	return removed
}

// save 原子写回 lock，条目按名字排序。
func (l *Lock) save(path string) error {
	l.Version = lockVersion
	l.sort()
	b, err := json.MarshalIndent(l, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	tmp, err := os.CreateTemp(filepath.Dir(path), ".skills-lock-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, 0o644); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

// treeState 是目录内容的确定性摘要。
type treeState struct {
	Hash  string
	Files int
}

// hashTree 计算目录摘要：路径 + 权限位 + 内容哈希，排序遍历。
func hashTree(root string) (treeState, error) {
	h := sha256.New()
	files := 0
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if p != root && ignoredName(name) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		switch {
		case info.Mode()&os.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			fmt.Fprintf(h, "%s\x00link\x00%s\n", rel, target)
		case info.Mode().IsRegular():
			sum, err := fileSHA256(p)
			if err != nil {
				return err
			}
			mode := "644"
			if info.Mode().Perm()&0o111 != 0 {
				mode = "755"
			}
			fmt.Fprintf(h, "%s\x00%s\x00%s\n", rel, mode, sum)
		default:
			return nil
		}
		files++
		return nil
	})
	if err != nil {
		return treeState{}, err
	}
	return treeState{Hash: hex.EncodeToString(h.Sum(nil)), Files: files}, nil
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// copyTree 复制目录，保留权限位与符号链接，跳过本机噪声文件。
func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		if rel == "." {
			return os.MkdirAll(dst, 0o755)
		}
		name := d.Name()
		if ignoredName(name) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		target := filepath.Join(dst, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			return os.MkdirAll(target, 0o755)
		case info.Mode()&os.ModeSymlink != 0:
			link, err := os.Readlink(p)
			if err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			_ = os.Remove(target)
			return os.Symlink(link, target)
		case info.Mode().IsRegular():
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			mode := info.Mode().Perm()
			if mode == 0 {
				mode = 0o644
			}
			return copyFile(p, target, mode)
		default:
			return nil
		}
	})
}

func copyFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// replaceDir 用 src 的内容整体替换 dst：先写同级 staging，再原子换名。
func replaceDir(dst, src string) error {
	parent := filepath.Dir(dst)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(parent, ".skills-new-")
	if err != nil {
		return err
	}
	if err := copyTree(src, stage); err != nil {
		os.RemoveAll(stage)
		return err
	}
	bak := ""
	if _, err := os.Lstat(dst); err == nil {
		bak = dst + ".skills-old"
		if err := os.RemoveAll(bak); err != nil {
			os.RemoveAll(stage)
			return err
		}
		if err := os.Rename(dst, bak); err != nil {
			os.RemoveAll(stage)
			return err
		}
	}
	if err := os.Rename(stage, dst); err != nil {
		if bak != "" {
			_ = os.Rename(bak, dst)
		}
		os.RemoveAll(stage)
		return err
	}
	if bak != "" {
		_ = os.RemoveAll(bak)
	}
	return nil
}

// clearTree 清空目录内容但保留 .git。
func clearTree(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.Name() == ".git" {
			continue
		}
		if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

// extractTar 解出 git archive 的 tar 流。
func extractTar(r io.Reader, dest string) error {
	tr := tar.NewReader(r)
	var links []*tar.Header
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		name := filepath.Clean(hdr.Name)
		if name == "." {
			continue
		}
		if filepath.IsAbs(name) || strings.HasPrefix(name, "..") {
			return fmt.Errorf("tar 中包含非法路径 %q", hdr.Name)
		}
		target := filepath.Join(dest, name)
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			mode := os.FileMode(hdr.Mode).Perm()
			if mode == 0 {
				mode = 0o644
			}
			f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
			if err != nil {
				return err
			}
			if _, err := io.Copy(f, tr); err != nil {
				f.Close()
				return err
			}
			if err := f.Close(); err != nil {
				return err
			}
		case tar.TypeSymlink:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			_ = os.Remove(target)
			if err := os.Symlink(hdr.Linkname, target); err != nil {
				return err
			}
		case tar.TypeLink:
			links = append(links, hdr)
		}
	}
	// 硬链接可能先于目标文件出现，最后补。
	for _, hdr := range links {
		target := filepath.Join(dest, filepath.Clean(hdr.Name))
		linkSrc := filepath.Join(dest, filepath.Clean(hdr.Linkname))
		if err := os.Link(linkSrc, target); err != nil {
			return err
		}
	}
	return nil
}

// ignoredName 是不参与哈希与复制的本机噪声文件。
func ignoredName(name string) bool {
	switch name {
	case ".git", ".DS_Store", "node_modules", "_user_meta.json", "__pycache__":
		return true
	}
	if strings.HasPrefix(name, ".skills-") {
		return true
	}
	return strings.HasSuffix(name, ".pyc")
}

// findRoot 从 start 向上查找仓库根。
func findRoot(start string) (string, error) {
	dir, err := filepath.Abs(start)
	if err != nil {
		return "", err
	}
	for {
		if isFile(filepath.Join(dir, lockFileName)) {
			return dir, nil
		}
		if isDir(filepath.Join(dir, ".git")) && isDir(filepath.Join(dir, "skills")) {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "", fmt.Errorf("未找到仓库根（向上查找 %s 失败，可用 --root 指定）", lockFileName)
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func isHex40(s string) bool {
	if len(s) != 40 {
		return false
	}
	for _, c := range s {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func shortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

// label 用于展示：tag + 短 SHA，没有 tag 时只显示短 SHA。
func label(sha, tag string) string {
	if tag != "" {
		return fmt.Sprintf("%s %s", tag, shortSHA(sha))
	}
	return shortSHA(sha)
}

// hashTreeSkip 与 hashTree 相同，但跳过 rel 路径集合里的文件（用于忽略未纳入 git 的本地文件）。
func hashTreeSkip(root string, skip map[string]bool) (treeState, error) {
	h := sha256.New()
	files := 0
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p != root && ignoredName(d.Name()) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		rel, relErr := filepath.Rel(root, p)
		if relErr != nil {
			return relErr
		}
		relSlash := filepath.ToSlash(rel)
		if skip[relSlash] {
			return nil
		}
		info, infoErr := d.Info()
		if infoErr != nil {
			return infoErr
		}
		switch {
		case info.Mode()&os.ModeSymlink != 0:
			target, readErr := os.Readlink(p)
			if readErr != nil {
				return readErr
			}
			fmt.Fprintf(h, "%s\x00link\x00%s\n", relSlash, target)
		case info.Mode().IsRegular():
			sum, sumErr := fileSHA256(p)
			if sumErr != nil {
				return sumErr
			}
			mode := "644"
			if info.Mode().Perm()&0o111 != 0 {
				mode = "755"
			}
			fmt.Fprintf(h, "%s\x00%s\x00%s\n", relSlash, mode, sum)
		default:
			return nil
		}
		files++
		return nil
	})
	if err != nil {
		return treeState{}, err
	}
	return treeState{Hash: fmt.Sprintf("%x", h.Sum(nil)), Files: files}, nil
}
