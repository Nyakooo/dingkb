package main

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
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

	var done atomic.Int64
	return forEachConcurrent(ctx, len(uids), syncWorkers(), func(_ context.Context, i int) error {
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
			return nil
		}
		ext := safeExtension(filepath.Base(src))
		rel := filepath.ToSlash(filepath.Join("avatars", idHash(uid+"\x00"+filepath.Base(src))+ext))
		if e := copyResource(src, filepath.Join(c.Root, filepath.FromSlash(rel))); e != nil {
			return nil
		}
		_, e := db.Exec(`INSERT INTO avatars(uid,local_path) VALUES(?,?) ON CONFLICT(uid) DO UPDATE SET local_path=excluded.local_path`, uid, rel)
		return e
	})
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
