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
