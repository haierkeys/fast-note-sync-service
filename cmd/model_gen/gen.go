package main

// gorm gen configure
import (
	"go/format"
	"os"
	"reflect"
	"strings"

	"github.com/haierkeys/fast-note-sync-service/internal/query"
	"gorm.io/gen"
)

func main() {
	g := gen.NewGenerator(gen.Config{
		// 默认会在 OutPath 目录生成CRUD代码，并且同目录下生成 model 包
		// 所以OutPath最终package不能设置为model，在有数据库表同步的情况下会产生冲突
		// 若一定要使用可以通过ModelPkgPath单独指定model package的名称
		OutPath: "./internal/query",
		/* ModelPkgPath: "dal/model"*/
		// gen.WithoutContext：禁用WithContext模式
		// gen.WithDefaultQuery：生成一个全局Query对象Q
		// gen.WithQueryInterface：生成Query接口
		Mode:             gen.WithQueryInterface,
		WithUnitTest:     false,
		FieldWithTypeTag: false,
	})
	source, err := format.Source([]byte(autoMigrateSource()))
	if err != nil {
		panic(err)
	}
	if err := os.WriteFile(g.OutPath[0:len(g.OutPath)-6]+"/model/model.go", source, os.ModePerm); err != nil {
		panic(err)
	}
}

func autoMigrateSource() string {
	v := reflect.ValueOf(query.Query{})
	goContent := `
package model

import (
	"gorm.io/gorm"
)



func AutoMigrate(db *gorm.DB, key string) error {
	if db == nil {
		return nil
	}
	switch key {
`
	goContentFunc := `
	case "{NAME}":
		return db.AutoMigrate({NAME}{})
`

	if v.Kind() == reflect.Struct {
		t := v.Type()
		fields := []string{}
		for i := 0; i < v.NumField(); i++ {
			field := t.Field(i)
			if field.Name == "db" {
				continue
			}
			// NoteTag has no generated query field. Preserve its migration.
			if field.Name == "Setting" {
				if _, generated := t.FieldByName("NoteTag"); !generated {
					goContent += strings.ReplaceAll(goContentFunc, "{NAME}", "NoteTag")
				}
			}
			fields = append(fields, field.Name+"{}")
			block := strings.ReplaceAll(goContentFunc, "{NAME}", field.Name)
			if field.Name == "Setting" {
				block = strings.Replace(block, "Setting{}", "Setting{}, SettingHistory{}", 1)
			}
			goContent += block
			//goContentHeader += fmt.Sprintf("type %s = %s\n", field.Name, field.Type.Name())
		}
		//goContent += "\tcase \"\":\n\t\treturn db.AutoMigrate(" + strings.Join(fields, ", ") + ")"
		// UserOIDCIdentity is maintained manually and has no generated query field.
		goContent += strings.ReplaceAll(goContentFunc, "{NAME}", "UserOIDCIdentity")
		goContent += "\t}\n\treturn nil\n}"
	}
	return goContent
}
