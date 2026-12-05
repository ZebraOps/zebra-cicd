package service

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/ZebraOps/zebra-cicd/internal/model"
	"gorm.io/gorm"
)

// 参数模板：一组可复用的键值，模板本体只写 {{KEY}}。
//
// 取值优先级（低 → 高）：
//  1. 项目默认参数模板（repos.deployment_param_template_id）
//  2. 应用参数模板（applications.deployment_param_template_id）
//  3. 环境级覆盖（application_deployments.params_override，只写要改的键）
//
// 内置变量（项目/应用/环境/镜像/tag 等）优先级最高，参数模板不能覆盖它们——
// 否则有人写个 REPLICAS 之外的 IMAGE_TAG 就能把发布指到别的镜像。
func (s *DeployService) deploymentParams(repoID, appID, envID uint) map[string]string {
	out := map[string]string{}

	apply := func(tplID *uint) {
		if tplID == nil || *tplID == 0 {
			return
		}
		var tpl model.ParamTemplate
		if err := s.db.First(&tpl, *tplID).Error; err != nil {
			return
		}
		var items []model.ParamItem
		if err := json.Unmarshal([]byte(tpl.ItemsJSON), &items); err != nil {
			return
		}
		for _, it := range items {
			if strings.TrimSpace(it.Key) == "" {
				continue
			}
			out[strings.ToUpper(strings.TrimSpace(it.Key))] = it.Default
		}
	}

	// 1) 项目默认
	if repoID > 0 {
		var repo model.Repo
		if err := s.db.First(&repo, repoID).Error; err == nil {
			apply(repo.DeploymentParamTemplateID)
		}
	}
	// 2) 应用
	if appID > 0 {
		var app model.Application
		if err := s.db.First(&app, appID).Error; err == nil {
			apply(app.DeploymentParamTemplateID)
		}
	}
	// 3) 环境覆盖
	if appID > 0 && envID > 0 {
		var cfg model.ApplicationDeployment
		if err := s.db.Where("application_id = ? AND environment_id = ?", appID, envID).First(&cfg).Error; err == nil {
			if strings.TrimSpace(cfg.ParamsOverride) != "" {
				var ov map[string]string
				if err := json.Unmarshal([]byte(cfg.ParamsOverride), &ov); err == nil {
					for k, v := range ov {
						out[strings.ToUpper(strings.TrimSpace(k))] = v
					}
				}
			}
		}
	}
	return out
}

// ParamTemplateService 参数模板 CRUD
type ParamTemplateService struct {
	db *gorm.DB
}

func NewParamTemplateService(db *gorm.DB) *ParamTemplateService {
	return &ParamTemplateService{db: db}
}

type ParamTemplateRequest struct {
	Name        string            `json:"name"`
	Kind        string            `json:"kind"` // build / deployment
	Description string            `json:"description"`
	Items       []model.ParamItem `json:"items"`
	Operator    string            `json:"-"`
}

type ParamTemplateResp struct {
	model.ParamTemplate
	Items []model.ParamItem `json:"items"`
}

func (s *ParamTemplateService) List(kind string) ([]ParamTemplateResp, error) {
	var rows []model.ParamTemplate
	q := s.db.Order("kind, id")
	if kind != "" {
		q = q.Where("kind = ?", kind)
	}
	if err := q.Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]ParamTemplateResp, 0, len(rows))
	for i := range rows {
		var items []model.ParamItem
		_ = json.Unmarshal([]byte(rows[i].ItemsJSON), &items)
		out = append(out, ParamTemplateResp{ParamTemplate: rows[i], Items: items})
	}
	return out, nil
}

func (s *ParamTemplateService) Get(id uint) (*ParamTemplateResp, error) {
	var row model.ParamTemplate
	if err := s.db.First(&row, id).Error; err != nil {
		return nil, fmt.Errorf("参数模板不存在")
	}
	var items []model.ParamItem
	_ = json.Unmarshal([]byte(row.ItemsJSON), &items)
	return &ParamTemplateResp{ParamTemplate: row, Items: items}, nil
}

func (s *ParamTemplateService) Create(req ParamTemplateRequest) (*ParamTemplateResp, error) {
	if strings.TrimSpace(req.Name) == "" {
		return nil, fmt.Errorf("参数模板名必填")
	}
	if req.Kind != "build" && req.Kind != "deployment" {
		return nil, fmt.Errorf("kind 只能是 build 或 deployment")
	}
	if err := validateParamItems(req.Items); err != nil {
		return nil, err
	}
	items, _ := json.Marshal(req.Items)
	row := &model.ParamTemplate{
		Name: req.Name, Kind: req.Kind, Description: req.Description,
		ItemsJSON: string(items), Creator: req.Operator, Updater: req.Operator,
	}
	if err := s.db.Create(row).Error; err != nil {
		return nil, err
	}
	return s.Get(row.ID)
}

func (s *ParamTemplateService) Update(id uint, req ParamTemplateRequest) (*ParamTemplateResp, error) {
	var row model.ParamTemplate
	if err := s.db.First(&row, id).Error; err != nil {
		return nil, fmt.Errorf("参数模板不存在")
	}
	if err := validateParamItems(req.Items); err != nil {
		return nil, err
	}
	// 先存旧内容：参数模板一改，所有引用它的项目下次发布就跟着变
	s.snapshotHistory(row, req.Operator, "修改前")
	items, _ := json.Marshal(req.Items)
	if req.Name != "" {
		row.Name = req.Name
	}
	row.Description = req.Description
	row.ItemsJSON = string(items)
	row.Updater = req.Operator
	if err := s.db.Save(&row).Error; err != nil {
		return nil, err
	}
	return s.Get(row.ID)
}

func (s *ParamTemplateService) Delete(id uint) error {
	// 被项目/应用引用时不允许删：否则那些项目的发布参数会突然全部落空
	var repoCount, appCount int64
	s.db.Model(&model.Repo{}).Where("deployment_param_template_id = ? OR build_param_template_id = ?", id, id).Count(&repoCount)
	s.db.Model(&model.Application{}).Where("deployment_param_template_id = ? OR build_param_template_id = ?", id, id).Count(&appCount)
	if repoCount+appCount > 0 {
		return fmt.Errorf("还有 %d 个项目 / %d 个应用在用这个参数模板，先解除绑定", repoCount, appCount)
	}
	return s.db.Delete(&model.ParamTemplate{}, id).Error
}

// validateParamItems 参数项的静态校验：
// 键名要能当占位符用（大写字母/数字/下划线），且不能和内置变量重名（内置优先，写了也没用，容易误导）。
func validateParamItems(items []model.ParamItem) error {
	builtin := map[string]bool{
		"PROJECT_NAME": true, "PROJECT_CODE": true, "PROJECT_CNAME": true, "PROJECT_REPO_URL": true,
		"APP_NAME": true, "APP_CODE": true, "APP_CNAME": true, "ENV_NAME": true, "ENV_ID": true,
		"NAMESPACE": true, "CLUSTER_NAME": true, "REGISTRY": true, "HARBOR_PROJECT": true,
		"IMAGE_NAME": true, "IMAGE_REPO": true, "IMAGE_TAG": true, "IMAGE_DIGEST": true,
		"DEPLOY_TASK_ID": true, "DEPLOYED_AT": true, "BRANCH": true, "DEPLOYMENT_NAME": true,
	}
	for _, it := range items {
		k := strings.ToUpper(strings.TrimSpace(it.Key))
		if k == "" {
			return fmt.Errorf("参数项缺少 key")
		}
		if !placeholderKeyOK(k) {
			return fmt.Errorf("参数 key「%s」不合法：只能大写字母、数字、下划线", it.Key)
		}
		if builtin[k] {
			return fmt.Errorf("参数 key「%s」和内置变量重名，内置变量优先级更高，写了不会生效", it.Key)
		}
		if it.Type != "" && it.Type != "string" && it.Type != "number" && it.Type != "bool" {
			return fmt.Errorf("参数「%s」的类型只能是 string/number/bool", it.Key)
		}
	}
	return nil
}

func placeholderKeyOK(k string) bool {
	if k == "" {
		return false
	}
	for _, r := range k {
		switch {
		case r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_':
		default:
			return false
		}
	}
	return true
}

// buildParams 构建参数模板的键值（项目 → 应用，环境级覆盖不参与构建）。
// 这些键会变成 Jenkins 任务的 String 参数，pipeline 里可以直接 params.BUILD_PATH。
// SnapshotTaskParams 把这条任务「实际生效的」构建参数与部署参数拍成 JSON 快照, 存进任务行。
// 目的有两个：详情页能直接看出这次用了几副本 / 探针多少秒；参数模板以后改了,
// 历史任务也不会跟着变，排障时不会被误导。
func (s *DeployService) SnapshotTaskParams(t *model.DeployTask) {
	repoID := uint(0)
	if repo, err := s.repoForTask(t); err == nil {
		repoID = repo.ID
	}

	build := s.buildParams(repoID, t.ProjectID)
	deploy := s.deploymentParams(repoID, t.ProjectID, t.EnvID)
	fillProbeDefaults(deploy)

	// 端口和探活路径来自应用配置，参数模板里没有，补进去才看得懂探针在探谁
	var app model.Application
	if err := s.db.First(&app, t.ProjectID).Error; err == nil {
		if app.ListenPort > 0 {
			deploy["SERVICE_PORT"] = strconv.Itoa(app.ListenPort)
		}
		if app.HealthCheckURL != "" {
			deploy["HEALTH_PATH"] = app.HealthCheckURL
		}
	}

	if b, err := json.Marshal(build); err == nil {
		t.BuildParams = string(b)
	}
	if d, err := json.Marshal(deploy); err == nil {
		t.DeployParams = string(d)
	}
}

func (s *DeployService) buildParams(repoID, appID uint) map[string]string {
	out := map[string]string{}
	apply := func(tplID *uint) {
		if tplID == nil || *tplID == 0 {
			return
		}
		var tpl model.ParamTemplate
		if err := s.db.First(&tpl, *tplID).Error; err != nil {
			return
		}
		var items []model.ParamItem
		if err := json.Unmarshal([]byte(tpl.ItemsJSON), &items); err != nil {
			return
		}
		for _, it := range items {
			if k := strings.ToUpper(strings.TrimSpace(it.Key)); k != "" {
				out[k] = it.Default
			}
		}
	}
	if repoID > 0 {
		var repo model.Repo
		if err := s.db.First(&repo, repoID).Error; err == nil {
			apply(repo.BuildParamTemplateID)
		}
	}
	if appID > 0 {
		var app model.Application
		if err := s.db.First(&app, appID).Error; err == nil {
			apply(app.BuildParamTemplateID)
		}
	}
	return out
}

// ParamTemplateHistory 参数模板的历史快照。
//
// 为什么要历史：参数模板是「一次改错，所有引用它的项目一起变」的对象——
// 比如把 REPLICAS 从 2 改成 20，下一次发布就是 20 副本。回滚必须能回到上一版，
// 否则只能靠记忆或者从备份里刨。
type ParamTemplateHistory struct {
	ID         uint      `gorm:"primaryKey" json:"id"`
	TemplateID uint      `gorm:"index" json:"template_id"`
	Version    int       `json:"version"`
	Name       string    `gorm:"size:128" json:"name"`
	ItemsJSON  string    `gorm:"type:text" json:"-"`
	ItemCount  int       `json:"item_count"`
	Operator   string    `gorm:"size:64" json:"operator"`
	Note       string    `gorm:"size:255" json:"note"`
	CreatedAt  time.Time `json:"created_at"`
}

func (ParamTemplateHistory) TableName() string { return "param_template_histories" }

// snapshotHistory 保存一份快照（在**修改前**调用，存的是旧内容）
func (s *ParamTemplateService) snapshotHistory(row model.ParamTemplate, operator, note string) {
	if s.db == nil {
		return
	}
	var count int64
	s.db.Model(&ParamTemplateHistory{}).Where("template_id = ?", row.ID).Count(&count)
	var items []model.ParamItem
	_ = json.Unmarshal([]byte(row.ItemsJSON), &items)
	_ = s.db.Create(&ParamTemplateHistory{
		TemplateID: row.ID, Version: int(count) + 1, Name: row.Name,
		ItemsJSON: row.ItemsJSON, ItemCount: len(items), Operator: operator, Note: note,
	}).Error
}

// ListHistory 列出版本（不含内容）
func (s *ParamTemplateService) ListHistory(templateID uint) ([]ParamTemplateHistory, error) {
	var rows []ParamTemplateHistory
	err := s.db.Where("template_id = ?", templateID).Order("id DESC").Limit(50).Find(&rows).Error
	return rows, err
}

// RestoreHistory 回滚到某个历史版本（回滚前先把当前内容也存一份）
func (s *ParamTemplateService) RestoreHistory(templateID, historyID uint, operator string) (*ParamTemplateResp, error) {
	var h ParamTemplateHistory
	if err := s.db.Where("template_id = ?", templateID).First(&h, historyID).Error; err != nil {
		return nil, fmt.Errorf("历史版本不存在")
	}
	var row model.ParamTemplate
	if err := s.db.First(&row, templateID).Error; err != nil {
		return nil, fmt.Errorf("参数模板不存在")
	}
	s.snapshotHistory(row, operator, "回滚前保存")
	row.ItemsJSON = h.ItemsJSON
	row.Updater = operator
	if err := s.db.Save(&row).Error; err != nil {
		return nil, err
	}
	return s.Get(row.ID)
}
