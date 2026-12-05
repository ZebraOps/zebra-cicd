// migrate-creds：把历史明文凭据加密成 enc:v1: 格式（可重复执行）。
//
// 为什么需要单独一步：加密钩子只对**之后**的写入生效。库里已经存在的
// K8s token / Git token / SSH 私钥 / 镜像仓库口令必须重新 Save 一次才会被加密。
//
// 幂等：Encrypt 遇到已加密内容会原样返回，所以重复跑不会二次加密。
// 安全：不打印任何凭据值，只打印「表名 + 处理行数」。
//
// 用法（在 ZebraCICD 目录）：
//   ZEBRA_APP_DATABASEURL=postgres://... ZEBRA_FIELD_KEY=<64位hex> go run ./cmd/migrate-creds
//   ... --dry-run     只统计要处理多少行
package main

import (
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/ZebraOps/zebra-cicd/internal/fieldcrypt"
	"github.com/ZebraOps/zebra-cicd/internal/model"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func main() {
	dry := flag.Bool("dry-run", false, "只统计，不写库")
	flag.Parse()

	if err := fieldcrypt.Init(); err != nil {
		fmt.Println("❌ 加密未启用：", err)
		os.Exit(2)
	}

	dsn := os.Getenv("ZEBRA_APP_DATABASEURL")
	if dsn == "" {
		fmt.Println("❌ 需要 ZEBRA_APP_DATABASEURL")
		os.Exit(2)
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		fmt.Println("❌ 连接数据库失败：", err)
		os.Exit(2)
	}

	total := 0
	total += migrate(db, "k8s_clusters", []string{"token", "ca_cert", "client_cert", "client_key"}, *dry)
	total += migrate(db, "git_servers", []string{"token"}, *dry)
	total += migrate(db, "image_repositories", []string{"password"}, *dry)
	total += migrate(db, "servers", []string{"password", "private_key"}, *dry)
	total += migrate(db, "cloud_providers", []string{"secret_key"}, *dry)

	fmt.Printf("\n合计需要加密 %d 行\n", total)
	if *dry {
		fmt.Println("（--dry-run，未写库）")
	}
}

// migrate 逐行读出来再 Save，借模型的 BeforeSave 钩子完成加密。
// 不用 Update(map)：map 形式不触发钩子，会把明文原样写回去。
func migrate(db *gorm.DB, table string, fields []string, dry bool) int {
	var rows []map[string]any
	where := make([]string, 0, len(fields))
	args := make([]any, 0, len(fields))
	for _, f := range fields {
		where = append(where, fmt.Sprintf("(%s IS NOT NULL AND %s <> '' AND %s NOT LIKE 'enc:v1:%%')", f, f, f))
		args = append(args, nil)
	}
	_ = args
	if err := db.Table(table).Where(strings.Join(where, " OR ")).Find(&rows).Error; err != nil {
		fmt.Printf("  %-20s 读取失败：%v\n", table, err)
		return 0
	}
	if len(rows) == 0 {
		fmt.Printf("  %-20s 无需处理\n", table)
		return 0
	}
	ids := make([]any, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r["id"])
	}
	if dry {
		fmt.Printf("  %-20s 待加密 %d 行\n", table, len(ids))
		return len(ids)
	}

	var affected int
	switch table {
	case "k8s_clusters":
		var list []model.K8SCluster
		if err := db.Where("id IN ?", ids).Find(&list).Error; err == nil {
			for i := range list {
				if err := db.Save(&list[i]).Error; err == nil {
					affected++
				}
			}
		}
	case "git_servers":
		var list []model.GitServer
		if err := db.Where("id IN ?", ids).Find(&list).Error; err == nil {
			for i := range list {
				if err := db.Save(&list[i]).Error; err == nil {
					affected++
				}
			}
		}
	case "image_repositories":
		var list []model.ImageRepository
		if err := db.Where("id IN ?", ids).Find(&list).Error; err == nil {
			for i := range list {
				if err := db.Save(&list[i]).Error; err == nil {
					affected++
				}
			}
		}
	case "servers":
		var list []model.Server
		if err := db.Where("id IN ?", ids).Find(&list).Error; err == nil {
			for i := range list {
				if err := db.Save(&list[i]).Error; err == nil {
					affected++
				}
			}
		}
	case "cloud_providers":
		var list []model.CloudProvider
		if err := db.Where("id IN ?", ids).Find(&list).Error; err == nil {
			for i := range list {
				if err := db.Save(&list[i]).Error; err == nil {
					affected++
				}
			}
		}
	}
	fmt.Printf("  %-20s 已加密 %d/%d 行\n", table, affected, len(ids))
	return affected
}
