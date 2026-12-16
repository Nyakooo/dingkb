package main

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"image"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

// syncAvatars 把本机钉钉缓存里的真实头像复制进知识库，供网页展示。
func syncAvatars(ctx context.Context, db *sql.DB, c config, s *chatStore, progress func(string, int, int)) error {
	rows, e := db.Query(`SELECT DISTINCT sender_id FROM messages WHERE sender_id<>''`)
	if e != nil {
		return e
	}
	var uids []string
	for rows.Next() {
		var uid string
		if e = rows.Scan(&uid); e != nil {
			rows.Close()
			return e
		}
		uids = append(uids, uid)
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return e
	}

	media := map[string][]string{}
	profiles, e := s.db.Query(`SELECT uid, coalesce(iconMediaId,''), coalesce(dynamicAvatarMediaId,'') FROM tbuser_profile_v2`)
	if e != nil {
		// 旧版钉钉库可能没有头像字段，头像属于辅助信息，跳过即可。
		return nil
	}
	for profiles.Next() {
		var uid, icon, dynamic string
		if e = profiles.Scan(&uid, &icon, &dynamic); e != nil {
			profiles.Close()
			return e
		}
		if icon != "" || dynamic != "" {
			media[uid] = []string{icon, dynamic}
		}
	}
	e = profiles.Err()
	profiles.Close()
	if e != nil {
		return e
	}

	logURLs := platformAvatarURLs(c.DataDir)
	var done atomic.Int64
	var remoteAttempts atomic.Int64
	e = forEachConcurrent(ctx, len(uids), syncWorkers(), func(_ context.Context, i int) error {
		uid := uids[i]
		defer func() {
			n := int(done.Add(1))
			if progress != nil && (n%16 == 0 || n == len(uids)) {
				progress("同步头像", n, len(uids))
			}
		}()
		var src string
		for _, id := range media[uid] {
			if src = avatarFileByMedia(c.DataDir, id); src != "" {
				break
			}
		}
		if src == "" {
			for _, id := range media[uid] {
				if err := syncRemoteAvatar(ctx, db, c.Root, uid, id, logURLs[strings.TrimPrefix(strings.TrimSpace(id), "@")], &remoteAttempts); err != nil {
					return err
				}
			}
			return nil
		}
		return syncAvatarResource(db, c.Root, uid, src)
	})
	if e != nil {
		return e
	}
	return syncGroupAvatars(ctx, db, c, s, progress, logURLs)
}

// syncGroupAvatars 把群聊图标同步到 avatars 表，键为 "g:<会话ID>"。
func syncGroupAvatars(ctx context.Context, db *sql.DB, c config, s *chatStore, progress func(string, int, int), logURLs map[string]string) error {
	media := map[string]string{}
	rows, e := s.db.Query(`SELECT cid, coalesce(icon,''), coalesce(groupIcon,'') FROM tbconversation`)
	if e != nil {
		return nil
	}
	for rows.Next() {
		var cid, icon, groupIcon string
		if e = rows.Scan(&cid, &icon, &groupIcon); e != nil {
			rows.Close()
			return e
		}
		if m := groupAvatarMedia(icon, groupIcon); m != "" {
			media[cid] = m
		}
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return e
	}

	var cids []string
	local, e := db.Query(`SELECT id FROM conversations WHERE kind='群聊'`)
	if e != nil {
		return e
	}
	for local.Next() {
		var cid string
		if e = local.Scan(&cid); e != nil {
			local.Close()
			return e
		}
		cids = append(cids, cid)
	}
	e = local.Err()
	local.Close()
	if e != nil {
		return e
	}
	if progress != nil {
		progress("同步群头像", 0, len(cids))
	}
	var done atomic.Int64
	var remoteAttempts atomic.Int64
	return forEachConcurrent(ctx, len(cids), syncWorkers(), func(_ context.Context, i int) error {
		cid := cids[i]
		defer func() {
			n := int(done.Add(1))
			if progress != nil && (n%8 == 0 || n == len(cids)) {
				progress("同步群头像", n, len(cids))
			}
		}()
		src := avatarFileByMedia(c.DataDir, media[cid])
		if src == "" {
			return syncRemoteAvatar(ctx, db, c.Root, "g:"+cid, media[cid], logURLs[strings.TrimPrefix(strings.TrimSpace(media[cid]), "@")], &remoteAttempts)
		}
		return syncAvatarResource(db, c.Root, "g:"+cid, src)
	})
}

func sameAssetStem(a, b string) bool {
	a = strings.TrimSpace(filepath.ToSlash(a))
	b = strings.TrimSpace(filepath.ToSlash(b))
	if a == "" || b == "" {
		return false
	}
	return strings.TrimSuffix(a, filepath.Ext(a)) == strings.TrimSuffix(b, filepath.Ext(b))
}

func regularFileExists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.Mode().IsRegular()
}

// syncAvatarResource 同步单个头像文件；若同一源头像已压缩为其他格式（如 .webp）且文件存在，直接沿用现路径不重复拷贝原图。
func syncAvatarResource(db *sql.DB, root, key, src string) error {
	ext := safeExtension(filepath.Base(src))
	rel := filepath.ToSlash(filepath.Join("avatars", idHash(key+"\x00"+filepath.Base(src))+ext))
	var existing string
	_ = db.QueryRow(`SELECT coalesce(local_path,'') FROM avatars WHERE uid=?`, key).Scan(&existing)
	if sameAssetStem(existing, rel) && regularFileExists(filepath.Join(root, filepath.FromSlash(existing))) {
		return nil
	}
	if e := copyResource(src, filepath.Join(root, filepath.FromSlash(rel))); e != nil {
		return nil
	}
	_, e := db.Exec(`INSERT INTO avatars(uid,local_path) VALUES(?,?) ON CONFLICT(uid) DO UPDATE SET opt_status=CASE WHEN local_path=excluded.local_path THEN opt_status ELSE '' END,local_path=excluded.local_path`, key, rel)
	return e
}

// groupAvatarMedia 从会话字段里挑出可用于群头像的 mediaId。
func groupAvatarMedia(icon, groupIcon string) string {
	for _, v := range []string{groupIcon, icon} {
		v = strings.TrimSpace(v)
		if strings.HasPrefix(v, "@") && !strings.Contains(v, "$:[") {
			return v
		}
	}
	return ""
}

// avatarFileByMedia 在钉钉 AvatarFiles 缓存里找指定 mediaId 的头像，优先大图。
func avatarFileByMedia(dataDir, mediaID string) string {
	id := strings.TrimPrefix(strings.TrimSpace(mediaID), "@")
	if id == "" || strings.ContainsAny(id, `*?[]\`) {
		return ""
	}
	files, _ := filepath.Glob(filepath.Join(dataDir, "AvatarFiles", id+"_*"))
	var best string
	var size int64
	for _, f := range files {
		if strings.Contains(filepath.Base(f), "_60x60q90") {
			continue
		}
		if st, e := os.Stat(f); e == nil && st.Mode().IsRegular() && st.Size() > size {
			best, size = f, st.Size()
		}
	}
	if best != "" {
		return best
	}
	for _, f := range files {
		if st, e := os.Stat(f); e == nil && st.Mode().IsRegular() {
			return f
		}
	}
	return ""
}

// avatarMediaURLs reconstructs public image URLs only when the media ID embeds dimensions.
func avatarMediaURLs(media string) []string {
	id := strings.TrimPrefix(strings.TrimSpace(media), "@")
	if len(id) == 0 || len(id) > 128 {
		return nil
	}
	b, err := base64.RawURLEncoding.DecodeString(id)
	if err != nil || len(b) < 4 {
		return nil
	}
	pop := func() int {
		if len(b) == 0 {
			return 0
		}
		if len(b) >= 3 && b[len(b)-3] == 0xcd {
			n := int(binary.BigEndian.Uint16(b[len(b)-2:]))
			b = b[:len(b)-3]
			return n
		}
		if len(b) >= 2 && b[len(b)-2] == 0xcc {
			n := int(b[len(b)-1])
			b = b[:len(b)-2]
			return n
		}
		if b[len(b)-1] < 128 {
			n := int(b[len(b)-1])
			b = b[:len(b)-1]
			return n
		}
		return 0
	}
	width, height := pop(), pop()
	if width <= 0 || height <= 0 || width > 10000 || height > 10000 {
		return nil
	}
	base := fmt.Sprintf("https://down-cdn.dingtalk.com/media/%s_%d_%d", id, width, height)
	return []string{base + ".jpg", base + ".png"}
}

func syncRemoteAvatar(ctx context.Context, db *sql.DB, root, uid, media, logURL string, attempts *atomic.Int64) error {
	urls := avatarMediaURLs(media)
	if platformAvatarURLAllowed(logURL) {
		urls = append([]string{logURL}, urls...)
	}
	if len(urls) == 0 {
		return nil
	}
	key := idHash(uid + "\x00" + media)
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS avatar_remote(key TEXT PRIMARY KEY,last_attempt INTEGER NOT NULL)`); err != nil {
		return err
	}
	var existing int
	if err := db.QueryRow(`SELECT count(*) FROM avatars WHERE uid=?`, uid).Scan(&existing); err != nil {
		return err
	}
	if existing > 0 {
		return nil
	}
	var last int64
	err := db.QueryRow(`SELECT last_attempt FROM avatar_remote WHERE key=?`, key).Scan(&last)
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	if time.Since(time.Unix(last, 0)) < 6*time.Hour {
		return nil
	}
	if attempts.Add(1) > 32 {
		return nil
	}
	if _, err = db.Exec(`INSERT INTO avatar_remote(key,last_attempt) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET last_attempt=excluded.last_attempt`, key, time.Now().Unix()); err != nil {
		return err
	}
	client := &http.Client{Timeout: 8 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return fmt.Errorf("too many redirects")
		}
		if platformAvatarURLAllowed(req.URL.String()) {
			return nil
		}
		_, err := allowedRemote(req.URL.String())
		return err
	}}
	for _, u := range urls {
		rel := filepath.ToSlash(filepath.Join("avatars", key+filepath.Ext(u)))
		path := filepath.Join(root, filepath.FromSlash(rel))
		if downloadAvatar(ctx, client, u, path) != nil {
			continue
		}
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		_, _, err = image.DecodeConfig(f)
		f.Close()
		if err != nil {
			os.Remove(path)
			continue
		}
		_, err = db.Exec(`INSERT INTO avatars(uid,local_path) VALUES(?,?) ON CONFLICT(uid) DO UPDATE SET local_path=excluded.local_path`, uid, rel)
		return err
	}
	return nil
}
