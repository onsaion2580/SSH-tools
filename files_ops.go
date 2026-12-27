package main

import (
	"encoding/base64"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"sshconsole/internal/files"
	"sshconsole/internal/winx"
)

// fileReq 是前端发过来的文件管理请求
type fileReq struct {
	Sid    string   `json:"sid"`
	Path   string   `json:"path"`
	Paths  []string `json:"paths"`
	To     string   `json:"to"`
	IsDir  bool     `json:"isDir"`
	Name   string   `json:"name"`
	Mode   string   `json:"mode"` // 755 这样的八进制
	Cut    bool     `json:"cut"`  // 粘贴时是剪切还是复制
	Append bool     `json:"append"`
	Data   string   `json:"data"`
	Panel  string   `json:"panel"`
	Client string   `json:"client"`
	Req    int64    `json:"req"`
	Format string   `json:"format"`
}

// dialogOwner 给系统文件对话框找一个合适的 owner：优先用发起请求的那个独立窗口
func dialogOwner(in fileReq) uintptr {
	kind := in.Panel
	if kind == "" {
		kind = "files"
	}
	if h := panelOwner(kind, in.Sid); h != 0 {
		return h
	}
	if w := currentWin(); w != nil {
		return uintptr(w.Window())
	}
	return 0
}

// shq 把参数包成 shell 单引号，路径里有空格、引号、$ 都不会被解释
func shq(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// filePerm 八进制权限转 os.FileMode（只取 rwx 九位）
func filePerm(v uint64) os.FileMode { return os.FileMode(v & 0o777) }

// execRemote 在会话上跑一条命令并核对退出码，避免 tar/unzip 报错却被当成成功。
func execRemote(s *session, cmd string) (string, error) {
	if s == nil {
		return "", fmt.Errorf("未连接")
	}
	c := s.connOrNil()
	if c == nil {
		return "", fmt.Errorf("未连接")
	}
	const marker = "@@SSHCONSOLE_RC:"
	out, err := c.Exec(cmd + `; __sshconsole_rc=$?; printf '\n` + marker + `%s\n' "$__sshconsole_rc"`)
	if err != nil {
		return out, err
	}
	i := strings.LastIndex(out, marker)
	if i < 0 {
		return out, fmt.Errorf("无法确认远端命令退出状态")
	}
	rc, convErr := strconv.Atoi(strings.TrimSpace(out[i+len(marker):]))
	if convErr != nil {
		return out, fmt.Errorf("远端命令返回了无效退出状态")
	}
	out = strings.TrimSuffix(out[:i], "\n")
	if rc != 0 {
		msg := shortOut(out)
		if msg == "" {
			msg = "无错误输出"
		}
		return out, fmt.Errorf("远端命令失败（退出码 %d）：%s", rc, msg)
	}
	return out, nil
}

// uniqueDest 目标已存在时自动改成「名字 (2)」这种，不覆盖用户已有的文件
func uniqueDest(fc *files.Client, p string) string {
	if !fc.Exists(p) {
		return p
	}
	dir, base := path.Split(p)
	ext := path.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	if stem == "" {
		stem, ext = base, ""
	}
	for i := 2; i < 1000; i++ {
		cand := path.Join(dir, fmt.Sprintf("%s (%d)%s", stem, i, ext))
		if !fc.Exists(cand) {
			return cand
		}
	}
	return p
}

// shortOut 把远端命令输出压成一行提示（最多 300 字）
func shortOut(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	if len(s) > 300 {
		s = s[:300] + "…"
	}
	return s
}

// runFileOp 在后台线程里跑一次文件操作，做完按 req 号广播给文件管理窗口。
// 之所以全部放后台：列一个慢盘目录、传一个大文件都可能几十秒，
// 放在 WebView2 的回调线程上会直接把整个界面卡死。
func runFileOp(method string, in fileReq) {
	op := strings.TrimPrefix(method, "files.")
	reply := func(m map[string]any) {
		m["type"] = "files"
		m["op"] = op
		m["req"] = in.Req
		m["sid"] = in.Sid
		m["client"] = in.Client
		broadcast(m)
	}
	defer func() {
		if r := recover(); r != nil {
			appendLog("panic in " + method + ": " + fmt.Sprint(r) + "\n" + string(debug.Stack()))
			reply(map[string]any{"ok": false, "message": fmt.Sprintf("文件操作内部错误：%v", r)})
		}
	}()

	s := getSession(in.Sid)
	if s == nil {
		reply(map[string]any{"ok": false, "message": "会话已关闭"})
		return
	}
	fc, err := s.fileClient()
	if err != nil {
		reply(map[string]any{"ok": false, "message": err.Error()})
		return
	}
	home := fc.Home()
	target := files.Clean(in.Path, home)

	// 批量删除时前端可能只传 paths
	paths := make([]string, 0, len(in.Paths))
	for _, p := range in.Paths {
		if q := strings.TrimSpace(p); q != "" {
			paths = append(paths, files.Clean(q, home))
		}
	}

	switch op {
	case "home":
		reply(map[string]any{"ok": true, "path": home, "home": home})

	case "list":
		list, err := fc.List(target)
		if err != nil {
			reply(map[string]any{"ok": false, "message": err.Error(), "path": target})
			return
		}
		reply(map[string]any{"ok": true, "path": target, "parent": files.Parent(target), "entries": list, "home": home})

	case "mkdir":
		if err := fc.Mkdir(target); err != nil {
			reply(map[string]any{"ok": false, "message": err.Error()})
			return
		}
		reply(map[string]any{"ok": true, "message": "已新建 " + path.Base(target)})

	case "newfile":
		if fc.Exists(target) {
			reply(map[string]any{"ok": false, "message": "同名文件已存在"})
			return
		}
		if err := fc.Create(target); err != nil {
			reply(map[string]any{"ok": false, "message": err.Error()})
			return
		}
		reply(map[string]any{"ok": true, "message": "已新建 " + path.Base(target)})

	case "remove":
		if len(paths) == 0 && target != "" {
			paths = append(paths, target)
		}
		if len(paths) == 0 {
			reply(map[string]any{"ok": false, "message": "没有选中文件"})
			return
		}
		okN := 0
		var fail []string
		for _, p := range paths {
			isDir := in.IsDir
			if st, err := fc.Stat(p); err == nil {
				isDir = st.IsDir
			}
			if err := fc.Remove(p, isDir); err != nil {
				fail = append(fail, path.Base(p)+"（"+err.Error()+"）")
				continue
			}
			okN++
		}
		msg := fmt.Sprintf("已删除 %d 项", okN)
		if len(fail) > 0 {
			msg = fmt.Sprintf("删除 %d 项，失败 %d 项：%s", okN, len(fail), strings.Join(fail, "；"))
		}
		reply(map[string]any{"ok": len(fail) == 0, "message": msg})

	case "rename":
		to := files.Clean(in.To, home)
		if to == target {
			reply(map[string]any{"ok": true})
			return
		}
		if err := fc.Rename(target, to); err != nil {
			reply(map[string]any{"ok": false, "message": err.Error()})
			return
		}
		reply(map[string]any{"ok": true, "message": "已重命名为 " + path.Base(to)})

	case "paste":
		// 目标目录就是窗口当前所在目录
		dstDir := target
		if st, err := fc.Stat(dstDir); err != nil || !st.IsDir {
			reply(map[string]any{"ok": false, "message": "目标不是目录"})
			return
		}
		okN := 0
		var fail []string
		for _, src := range paths {
			if path.Dir(src) == dstDir {
				// 粘到自己所在的目录：复制时自动改名，剪切时跳过
				if in.Cut {
					continue
				}
			}
			d := path.Join(dstDir, path.Base(src))
			if d == src {
				continue
			}
			if strings.HasPrefix(dstDir+"/", src+"/") {
				fail = append(fail, path.Base(src)+"（不能粘到自身目录里）")
				continue
			}
			d = uniqueDest(fc, d)
			var err error
			if in.Cut {
				err = fc.Rename(src, d)
			} else {
				err = fc.Copy(src, d)
			}
			if err != nil {
				fail = append(fail, path.Base(src)+"（"+err.Error()+"）")
				continue
			}
			okN++
		}
		verb := "复制"
		if in.Cut {
			verb = "移动"
		}
		msg := fmt.Sprintf("已%s %d 项", verb, okN)
		if len(fail) > 0 {
			msg += fmt.Sprintf("，失败 %d 项：%s", len(fail), strings.Join(fail, "；"))
		}
		reply(map[string]any{"ok": len(fail) == 0 && okN > 0, "message": msg})

	case "chmod":
		modeStr := strings.TrimSpace(in.Mode)
		if modeStr == "" {
			reply(map[string]any{"ok": false, "message": "权限不能为空"})
			return
		}
		v, perr := strconv.ParseUint(modeStr, 8, 32)
		if perr != nil || v > 0o777 {
			reply(map[string]any{"ok": false, "message": "权限要写成 755 / 644 这样的三位八进制"})
			return
		}
		if len(paths) == 0 && target != "" {
			paths = append(paths, target)
		}
		if len(paths) == 0 {
			reply(map[string]any{"ok": false, "message": "没有选中文件"})
			return
		}
		okN := 0
		var fail []string
		for _, p := range paths {
			if err := fc.Chmod(p, filePerm(v)); err != nil {
				fail = append(fail, path.Base(p)+"（"+err.Error()+"）")
				continue
			}
			okN++
		}
		msg := fmt.Sprintf("已把 %d 项权限改为 %s", okN, modeStr)
		if len(fail) > 0 {
			msg = fmt.Sprintf("%d 项已改，失败 %d 项：%s", okN, len(fail), strings.Join(fail, "；"))
		}
		reply(map[string]any{"ok": len(fail) == 0, "message": msg})

	case "compress":
		name := strings.TrimSpace(in.Name)
		if name == "" {
			name = "archive.tar.gz"
		}
		name = path.Base(name)
		if len(paths) == 0 {
			reply(map[string]any{"ok": false, "message": "没有选中文件"})
			return
		}
		bases := make([]string, 0, len(paths))
		for _, p := range paths {
			if path.Dir(p) != target {
				reply(map[string]any{"ok": false, "message": "只能压缩当前目录里的项目"})
				return
			}
			bases = append(bases, shq(path.Base(p)))
		}
		var cmd string
		lower := strings.ToLower(name)
		switch {
		case strings.HasSuffix(lower, ".zip"):
			cmd = "cd " + shq(target) + " && zip -r -q " + shq(name) + " " + strings.Join(bases, " ")
		default:
			if !strings.HasSuffix(lower, ".tar.gz") && !strings.HasSuffix(lower, ".tgz") {
				name += ".tar.gz"
			}
			cmd = "cd " + shq(target) + " && tar -czf " + shq(name) + " -- " + strings.Join(bases, " ")
		}
		out, cerr := execRemote(s, cmd)
		if cerr != nil {
			reply(map[string]any{"ok": false, "message": "压缩失败：" + cerr.Error() + " " + shortOut(out)})
			return
		}
		if !fc.Exists(path.Join(target, name)) {
			reply(map[string]any{"ok": false, "message": "压缩没有生成文件，可能服务器缺少对应命令"})
			return
		}
		reply(map[string]any{"ok": true, "message": "已压缩为 " + name})

	case "extract":
		if len(paths) == 0 {
			paths = append(paths, target)
		}
		to := target
		if strings.TrimSpace(in.To) != "" {
			to = files.Clean(in.To, home)
		}
		arc := paths[0]
		if st, err := fc.Stat(arc); err != nil {
			reply(map[string]any{"ok": false, "message": err.Error()})
			return
		} else if st.IsDir {
			reply(map[string]any{"ok": false, "message": "这是目录，不是压缩包"})
			return
		}
		base := path.Base(arc)
		lower := strings.ToLower(base)
		var cmd string
		switch {
		case strings.HasSuffix(lower, ".tar.gz"), strings.HasSuffix(lower, ".tgz"):
			cmd = "mkdir -p " + shq(to) + " && tar -xzf " + shq(arc) + " -C " + shq(to)
		case strings.HasSuffix(lower, ".tar.bz2"), strings.HasSuffix(lower, ".tbz2"):
			cmd = "mkdir -p " + shq(to) + " && tar -xjf " + shq(arc) + " -C " + shq(to)
		case strings.HasSuffix(lower, ".tar.xz"), strings.HasSuffix(lower, ".txz"):
			cmd = "mkdir -p " + shq(to) + " && tar -xJf " + shq(arc) + " -C " + shq(to)
		case strings.HasSuffix(lower, ".tar"):
			cmd = "mkdir -p " + shq(to) + " && tar -xf " + shq(arc) + " -C " + shq(to)
		case strings.HasSuffix(lower, ".zip"):
			cmd = "mkdir -p " + shq(to) + " && (command -v unzip >/dev/null 2>&1 && unzip -o -q " + shq(arc) + " -d " + shq(to) +
				" || (command -v python3 >/dev/null 2>&1 && python3 -m zipfile -e " + shq(arc) + " " + shq(to) + "))"
		case strings.HasSuffix(lower, ".gz"):
			plain := path.Join(to, strings.TrimSuffix(base, path.Ext(base)))
			cmd = "mkdir -p " + shq(to) + " && gunzip -c " + shq(arc) + " > " + shq(plain)
		default:
			reply(map[string]any{"ok": false, "message": "不支持解压这个格式：" + base})
			return
		}
		out, cerr := execRemote(s, cmd)
		if cerr != nil {
			reply(map[string]any{"ok": false, "message": "解压失败：" + cerr.Error() + " " + shortOut(out)})
			return
		}
		reply(map[string]any{"ok": true, "message": "已解压到 " + to})

	case "read":
		data, err := fc.ReadAll(target, 512*1024)
		if err != nil {
			reply(map[string]any{"ok": false, "message": err.Error()})
			return
		}
		reply(map[string]any{"ok": true, "path": target, "name": path.Base(target), "data": base64.StdEncoding.EncodeToString(data)})

	case "write":
		raw, derr := base64.StdEncoding.DecodeString(in.Data)
		if derr != nil {
			reply(map[string]any{"ok": false, "message": "内容解码失败"})
			return
		}
		if err := fc.WriteAll(target, raw); err != nil {
			reply(map[string]any{"ok": false, "message": err.Error()})
			return
		}
		reply(map[string]any{"ok": true, "message": "已保存 " + path.Base(target)})

	case "uploaddata":
		// 拖拽上传：前端把文件按块读成 base64 发过来，第一块覆盖、后续追加
		raw, derr := base64.StdEncoding.DecodeString(in.Data)
		if derr != nil {
			reply(map[string]any{"ok": false, "message": "内容解码失败"})
			return
		}
		if err := fc.WriteChunk(target, raw, in.Append); err != nil {
			reply(map[string]any{"ok": false, "message": err.Error()})
			return
		}
		reply(map[string]any{"ok": true, "bytes": len(raw), "path": target})

	case "uploadpaths":
		// 从资源管理器直接拖进窗口的本地路径（文件 / 文件夹都行）。
		// 页面里拿不到真实路径（WebView2 的拖放数据只有 File 对象），所以走原生拖放拿到路径后交到这里：
		// 目录在这里自己递归，进度照样推给「上传情况」。
		locals := in.Paths
		if len(locals) == 0 {
			reply(map[string]any{"ok": false, "message": "没有收到文件"})
			return
		}
		type job struct {
			local string
			rel   string
			size  int64
		}
		var jobs []job
		var dirs []string
		for _, lp := range locals {
			st, serr := os.Stat(lp)
			if serr != nil {
				reply(map[string]any{"ok": false, "message": "读不到本地文件：" + serr.Error()})
				return
			}
			base := filepath.Base(lp)
			if !st.IsDir() {
				jobs = append(jobs, job{local: lp, rel: base, size: st.Size()})
				continue
			}
			dirs = append(dirs, base)
			root := lp
			walkErr := filepath.WalkDir(root, func(p string, d os.DirEntry, werr error) error {
				if werr != nil {
					return werr
				}
				relp, rerr := filepath.Rel(root, p)
				if rerr != nil {
					return rerr
				}
				if relp == "." {
					return nil
				}
				rel := path.Join(base, filepath.ToSlash(relp))
				if d.IsDir() {
					dirs = append(dirs, rel)
					return nil
				}
				info, ierr := d.Info()
				if ierr != nil {
					return ierr
				}
				jobs = append(jobs, job{local: p, rel: rel, size: info.Size()})
				return nil
			})
			if walkErr != nil {
				reply(map[string]any{"ok": false, "message": "遍历本地文件夹失败：" + walkErr.Error()})
				return
			}
		}
		var fail []string
		// 目录按父在前的顺序建好；已存在不算失败，其余错误不能静默忽略。
		for _, d := range dirs {
			remoteDir := path.Join(target, d)
			if err := fc.Mkdir(remoteDir); err != nil && !fc.Exists(remoteDir) {
				fail = append(fail, d+"（"+err.Error()+"）")
			}
		}
		if len(jobs) == 0 {
			msg := "已上传空文件夹"
			if len(fail) > 0 {
				msg = "空文件夹创建失败：" + strings.Join(fail, "；")
			}
			reply(map[string]any{"ok": len(fail) == 0, "message": msg, "uploaded": 0, "failed": fail, "path": target})
			return
		}
		okN := 0
		for i, j := range jobs {
			task := fmt.Sprintf("%d-%d", in.Req, i)
			up := func(state string, done int64, msg string) {
				m := map[string]any{
					"type": "up", "sid": in.Sid, "req": in.Req, "id": task,
					"name": j.rel, "total": j.size, "done": done, "state": state,
					"index": i + 1, "count": len(jobs),
				}
				if msg != "" {
					m["message"] = msg
				}
				broadcast(m)
			}
			up("start", 0, "")
			last := time.Now()
			n, uerr := fc.UploadProgress(j.local, path.Join(target, j.rel), func(done int64) {
				if time.Since(last) < 120*time.Millisecond {
					return
				}
				last = time.Now()
				up("progress", done, "")
			})
			if uerr != nil {
				fail = append(fail, j.rel+"（"+uerr.Error()+"）")
				up("error", n, uerr.Error())
				continue
			}
			okN++
			up("done", n, "")
		}
		msg := fmt.Sprintf("已上传 %d 个文件", okN)
		if len(fail) > 0 {
			msg += "，失败 " + strings.Join(fail, "；")
		}
		reply(map[string]any{"ok": len(fail) == 0, "message": msg, "uploaded": okN, "failed": fail, "path": target})

	case "upload":
		owner := dialogOwner(in)
		local := <-winx.PickFilesAsync(owner, "选择要上传的文件")
		winx.RestoreIfMinimized(owner)
		if len(local) == 0 {
			reply(map[string]any{"ok": false, "cancel": true})
			return
		}
		okN := 0
		var fail []string
		for i, lp := range local {
			name := filepath.Base(lp)
			var size int64
			if st, serr := os.Stat(lp); serr == nil {
				size = st.Size()
			}
			task := fmt.Sprintf("%d-%d", in.Req, i)
			// 每个文件的进度都推给「上传情况」面板：开始 / 进行中 / 完成 / 失败
			up := func(state string, done int64, msg string) {
				m := map[string]any{
					"type": "up", "sid": in.Sid, "req": in.Req, "id": task,
					"name": name, "total": size, "done": done, "state": state,
					"index": i + 1, "count": len(local),
				}
				if msg != "" {
					m["message"] = msg
				}
				broadcast(m)
			}
			up("start", 0, "")
			last := time.Now()
			n, err := fc.UploadProgress(lp, path.Join(target, name), func(done int64) {
				if time.Since(last) < 120*time.Millisecond {
					return // 限流：小文件别把桥刷爆
				}
				last = time.Now()
				up("progress", done, "")
			})
			if err != nil {
				fail = append(fail, name+"（"+err.Error()+"）")
				up("error", n, err.Error())
				continue
			}
			okN++
			up("done", n, "")
		}
		msg := fmt.Sprintf("已上传 %d 个文件", okN)
		if len(fail) > 0 {
			msg += "，失败 " + strings.Join(fail, "；")
		}
		reply(map[string]any{"ok": len(fail) == 0, "message": msg, "uploaded": okN, "failed": fail, "path": target})

	case "download":
		owner := dialogOwner(in)
		name := in.Name
		if name == "" {
			name = path.Base(target)
		}
		// 目录不支持整包下载（避免在客户端自己拼 tar），这里挡一层并给出建议
		if st, err := fc.Stat(target); err == nil && st.IsDir {
			reply(map[string]any{"ok": false, "message": "目录不能直接下载：先勾选后点「压缩」，再把压缩包下载下来"})
			return
		}
		local := <-winx.PickSaveAsync(owner, "保存到本地", name)
		winx.RestoreIfMinimized(owner)
		if local == "" {
			reply(map[string]any{"ok": false, "cancel": true})
			return
		}
		n, err := fc.Download(target, local)
		if err != nil {
			reply(map[string]any{"ok": false, "message": err.Error()})
			return
		}
		reply(map[string]any{"ok": true, "message": fmt.Sprintf("已下载 %s（%s）", name, files.HumanSize(n)), "local": local, "size": n})

	default:
		reply(map[string]any{"ok": false, "message": "未知操作 " + op})
	}
}
