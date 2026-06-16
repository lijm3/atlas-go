// Package atlas（module 根包）持有编译期嵌入的静态资源，实现 P6 自包含单 exe：
// 零 cgo + go:embed → 一个 .exe 走到哪跑到哪，无需随附 roles/ 目录
// （消除 Python frozen 的 _MEIPASS 概念，方案 §0/§4.9）。
package atlas

import "embed"

// RolesFS 内嵌整个 roles/ 目录树（含各角色 role.yml）。
// 用 fs.Sub(RolesFS, "roles") 取以 roles 为根的子树喂给 role.LoadRegistryFS。
// all: 前缀确保以 . / _ 开头的文件也纳入（保险，当前 role.yml 用不到）。
//
//go:embed all:roles
var RolesFS embed.FS

// FrontendFS 内嵌前端构建产物 frontend/dist（index.html + assets/*.js/css + favicon）。
// 用 fs.Sub(FrontendFS, "frontend/dist") 取以 dist 为根的子树交给 HTTP 静态 serve。
// 复用 Python 仓库的 Svelte 构建产物、前端零改：同源访问下 api.ts 的 BASE="" 走相对路径，
// webview 指向 http://127.0.0.1:<port>/ 后 fetch / EventSource 自然同源（方案 §P5）。
//
//go:embed all:frontend/dist
var FrontendFS embed.FS
