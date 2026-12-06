package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"time"
)

// 任务状态
const (
	StatusQueued    = "queued"
	StatusRunning   = "running"
	StatusSucceeded = "succeeded"
	StatusFailed    = "failed"
	StatusCanceled  = "canceled"
	StatusPending   = "pending"  // 等待管理员审批（同步策略）
	StatusRejected  = "rejected" // 管理员拒绝
)

// active 表示任务还没有结束（排队、运行、待审批）。
func active(status string) bool {
	return status == StatusQueued || status == StatusRunning || status == StatusPending
}

// Job 是一次同步任务（对应 GitHub 上的一个 Issue）。
type Job struct {
	ID        int          `json:"id"`
	Kind      string       `json:"kind"`  // image | hf | file
	Input     string       `json:"input"` // 每行一项（已规范化的写法）
	MultiArch bool         `json:"multi_arch"`
	Status    string       `json:"status"`
	Created   time.Time    `json:"created_at"`
	Started   *time.Time   `json:"started_at,omitempty"`
	Finished  *time.Time   `json:"finished_at,omitempty"`
	Items     []string     `json:"items,omitempty"` // 校验通过、实际同步的条目（prepare 的输出）
	Origin    string       `json:"origin"`          // 提交时访问本服务的地址，用于生成结果里的链接
	Requester string       `json:"requester,omitempty"`
	Note      string       `json:"note,omitempty"`    // 审批记录等
	Results   []ItemResult `json:"results,omitempty"` // 每一项的结构化结果（同步脚本写出）
}

// Store 把任务保存在 <DATA_DIR>/jobs/<id>/ 下：job.json、report.md（结果）、log（运行日志）。
type Store struct {
	dir  string
	keep int

	mu   sync.Mutex
	jobs map[int]*Job
	next int
}

func OpenStore(dir string, keep int) (*Store, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	s := &Store{dir: dir, keep: keep, jobs: map[int]*Job{}, next: 1}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		id, err := strconv.Atoi(e.Name())
		if err != nil || !e.IsDir() {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name(), "job.json"))
		if err != nil {
			continue
		}
		var j Job
		if json.Unmarshal(b, &j) != nil || j.ID != id {
			continue
		}
		s.jobs[id] = &j
		if id >= s.next {
			s.next = id + 1
		}
	}
	return s, nil
}

// Dir 返回任务目录。
func (s *Store) Dir(id int) string { return filepath.Join(s.dir, strconv.Itoa(id)) }

// Create 新建任务并保存。
func (s *Store) Create(j *Job) error {
	s.mu.Lock()
	j.ID = s.next
	s.next++
	if j.Status != StatusPending {
		j.Status = StatusQueued
	}
	j.Created = time.Now().UTC()
	stored := *j // 保存副本：worker 修改的是 store 里的这一份，调用方手里的 j 不会被并发修改
	s.jobs[j.ID] = &stored
	s.mu.Unlock()
	if err := os.MkdirAll(s.Dir(j.ID), 0o755); err != nil {
		return err
	}
	if err := s.Save(j); err != nil {
		return err
	}
	s.prune()
	return nil
}

// Save 原子写入 job.json。
func (s *Store) Save(j *Job) error {
	s.mu.Lock()
	b, err := json.MarshalIndent(j, "", "  ")
	s.mu.Unlock()
	if err != nil {
		return err
	}
	p := filepath.Join(s.Dir(j.ID), "job.json")
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// Update 在锁内修改任务并保存。
func (s *Store) Update(id int, fn func(*Job)) (*Job, error) {
	s.mu.Lock()
	j, ok := s.jobs[id]
	if ok {
		fn(j)
	}
	s.mu.Unlock()
	if !ok {
		return nil, errors.New("任务不存在")
	}
	return j, s.Save(j)
}

// UpdateIf 在锁内检查条件，满足时修改并保存；返回是否修改。
func (s *Store) UpdateIf(id int, cond func(*Job) bool, fn func(*Job)) (bool, error) {
	s.mu.Lock()
	j, ok := s.jobs[id]
	if !ok || !cond(j) {
		s.mu.Unlock()
		return false, nil
	}
	fn(j)
	s.mu.Unlock()
	return true, s.Save(j)
}

// Get 返回任务副本。
func (s *Store) Get(id int) (Job, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, ok := s.jobs[id]
	if !ok {
		return Job{}, false
	}
	return *j, true
}

// List 按编号倒序返回最多 n 个任务。
func (s *Store) List(n int) []Job {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Job, 0, len(s.jobs))
	for _, j := range s.jobs {
		out = append(out, *j)
	}
	sort.Slice(out, func(a, b int) bool { return out[a].ID > out[b].ID })
	if n > 0 && len(out) > n {
		out = out[:n]
	}
	return out
}

// Pending 返回服务重启前未完成的任务（按编号顺序），它们会重新排队。
func (s *Store) Pending() []int {
	s.mu.Lock()
	defer s.mu.Unlock()
	var ids []int
	for id, j := range s.jobs {
		if j.Status == StatusQueued || j.Status == StatusRunning {
			ids = append(ids, id)
		}
	}
	sort.Ints(ids)
	return ids
}

// prune 只保留最近 keep 个已结束的任务。
func (s *Store) prune() {
	if s.keep <= 0 {
		return
	}
	s.mu.Lock()
	var done []int
	for id, j := range s.jobs {
		if !active(j.Status) {
			done = append(done, id)
		}
	}
	sort.Ints(done)
	var drop []int
	if len(done) > s.keep {
		drop = done[:len(done)-s.keep]
	}
	for _, id := range drop {
		delete(s.jobs, id)
	}
	s.mu.Unlock()
	for _, id := range drop {
		_ = os.RemoveAll(s.Dir(id))
	}
}

// ReadFile 读取任务目录下的文件（report.md / log）。
func (s *Store) ReadFile(id int, name string, offset int64, max int64) ([]byte, int64, error) {
	f, err := os.Open(filepath.Join(s.Dir(id), name))
	if errors.Is(err, os.ErrNotExist) {
		return nil, offset, nil
	}
	if err != nil {
		return nil, offset, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, offset, err
	}
	if offset < 0 || offset > st.Size() {
		offset = 0
	}
	n := st.Size() - offset
	if max > 0 && n > max {
		n = max
	}
	buf := make([]byte, n)
	if _, err := f.ReadAt(buf, offset); err != nil {
		return nil, offset, fmt.Errorf("读取 %s 失败：%w", name, err)
	}
	return buf, offset + n, nil
}
