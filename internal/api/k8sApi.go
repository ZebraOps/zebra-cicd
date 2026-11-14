package api

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ZebraOps/ZebraCICD/internal/model"
	"github.com/ZebraOps/ZebraCICD/internal/service"
	"github.com/ZebraOps/ZebraCICD/internal/types"
	"github.com/gin-gonic/gin"
)

// GetClusterByIDHandler 根据ID获取K8s集群
// @Summary 根据ID获取K8s集群
// @Description 根据集群ID获取K8s集群详情
// @Tags k8s
// @Produce json
// @Param id path int true "集群ID"
// @Success 200 {object} model.K8SCluster
// @Failure 400 {object} map[string]string
// @Failure 404 {object} map[string]string
// @Failure 500 {object} map[string]string
// @Router /api/k8s/clusters/{id} [get]
// maskClusterCredential 抹掉证书私钥与 Token 再返回（列表/详情本来会明文吐出来）。
func maskClusterCredential(k *model.K8SCluster) *model.K8SCluster {
	if k == nil {
		return nil
	}
	k.HasCredential = k.Token != "" || k.ClientKey != ""
	k.Token = ""
	k.ClientKey = ""
	return k
}
func GetClusterByIDHandler(c *gin.Context, svc *service.K8SService) {
	idStr := c.Param("id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		types.Error(c, http.StatusBadRequest, "invalid id format")
		return
	}

	cluster, err := svc.GetClusterByID(uint(id))
	if err != nil {
		types.Error(c, http.StatusNotFound, "cluster not found")
		return
	}
	types.Success(c, maskClusterCredential(cluster))
}

// ListClustersHandler 获取K8s集群列表
// @Summary 获取K8s集群列表
// @Description 获取所有K8s集群的列表，支持按名称、状态等条件查询
// @Tags k8s
// @Produce json
// @Param name query string false "集群名称"
// @Param enabled query bool false "是否启用"
// @Param vendor query string false "集群厂商"
// @Param environment query string false "集群环境"
// @Param page query int false "页码" default(1)
// @Param size query int false "页数" default(10)
// @Success 200 {object} types.Response{data=types.PageResponse{records=[]model.K8SCluster}}
// @Failure 500 {object} map[string]string
// @Router /api/k8s/clusters [get]
func ListClustersHandler(c *gin.Context, svc *service.K8SService) {
	// 解析查询参数
	name := c.Query("name")
	enabledStr := c.Query("enabled")
	vendor := c.Query("vendor")
	environment := c.Query("environment")

	var enabled *bool
	if enabledStr != "" {
		enabledVal, err := strconv.ParseBool(enabledStr)
		if err == nil {
			enabled = &enabledVal
		}
	}
	page := 1
	size := 10

	if pageStr := c.Query("page"); pageStr != "" {
		if p, err := strconv.Atoi(pageStr); err == nil && p > 0 {
			page = p
		}
	}

	if sizeStr := c.Query("size"); sizeStr != "" {
		if s, err := strconv.Atoi(sizeStr); err == nil && s > 0 {
			size = s
		}
	}

	// 构建查询条件
	conditions := types.ClusterQueryConditions{
		Name:        name,
		Enabled:     enabled,
		Vendor:      vendor,
		Environment: environment,
	}

	// 调用服务层获取分页数据
	clusters, total, err := svc.ListClustersWithConditions(conditions, page, size)
	if err != nil {
		types.Error(c, http.StatusInternalServerError, err.Error())
		return
	}

	for i := range clusters {
		maskClusterCredential(&clusters[i])
	}
	types.PageSuccess(c, total, clusters)
}

// UpdateClusterHandler 更新K8s集群
// @Summary 更新K8s集群
// @Description 根据集群ID更新K8s集群信息
// @Tags k8s
// @Accept json
// @Produce json
// @Param id path int true "集群ID"
// @Param cluster body model.K8SCluster true "K8s集群信息"
// @Success 200 {object} model.K8SCluster
// @Failure 400 {object} map[string]string
// @Failure 404 {object} map[string]string
// @Failure 500 {object} map[string]string
// @Router /api/k8s/clusters/{id} [put]
func UpdateClusterHandler(c *gin.Context, svc *service.K8SService) {
	idStr := c.Param("id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		types.Error(c, http.StatusBadRequest, "invalid id format")
		return
	}

	// 检查集群是否存在
	existingCluster, err := svc.GetClusterByID(uint(id))
	if err != nil {
		types.Error(c, http.StatusNotFound, "cluster not found")
		return
	}

	var req model.K8SCluster
	if err := c.ShouldBindJSON(&req); err != nil {
		types.Error(c, http.StatusBadRequest, err.Error())
		return
	}

	// 选择性更新字段
	if req.Name != "" {
		existingCluster.Name = req.Name
	}
	if req.Description != "" {
		existingCluster.Description = req.Description
	}
	if req.ApiServer != "" {
		existingCluster.ApiServer = req.ApiServer
	}
	if req.CaCert != "" {
		existingCluster.CaCert = req.CaCert
	}
	if req.ClientCert != "" {
		existingCluster.ClientCert = req.ClientCert
	}
	if req.ClientKey != "" {
		existingCluster.ClientKey = req.ClientKey
	}
	if req.Token != "" {
		existingCluster.Token = req.Token
	}
	if req.Namespace != "" {
		existingCluster.Namespace = req.Namespace
	}
	existingCluster.SkipVerify = req.SkipVerify
	existingCluster.IsActive = req.IsActive
	existingCluster.Vendor = req.Vendor
	existingCluster.Environment = req.Environment
	existingCluster.Enabled = req.Enabled

	if err := svc.UpdateCluster(existingCluster); err != nil {
		types.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	types.Success(c, maskClusterCredential(existingCluster))
}

// DeleteClusterHandler 删除K8s集群
// @Summary 删除K8s集群
// @Description 根据集群ID删除K8s集群
// @Tags k8s
// @Produce json
// @Param id path int true "集群ID"
// @Success 200 {object} map[string]string
// @Failure 400 {object} map[string]string
// @Failure 404 {object} map[string]string
// @Failure 500 {object} map[string]string
// @Router /api/k8s/clusters/{id} [delete]
func DeleteClusterHandler(c *gin.Context, svc *service.K8SService) {
	idStr := c.Param("id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		types.Error(c, http.StatusBadRequest, "invalid id format")
		return
	}

	if err := svc.DeleteCluster(uint(id)); err != nil {
		types.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	types.Success(c, gin.H{"message": "cluster deleted successfully"})
}

// CreateK8SClusterHandler 创建K8s集群
// @Summary 创建K8s集群
// @Description 创建一个新的K8s集群凭证
// @Tags k8s
// @Accept json
// @Produce json
// @Param cluster body model.K8SCluster true "K8s集群信息"
// @Success 201 {object} model.K8SCluster
// @Failure 400 {object} map[string]string
// @Failure 500 {object} map[string]string
// @Router /api/k8s/clusters [post]
func CreateK8SClusterHandler(c *gin.Context, svc *service.K8SService) {
	var req model.K8SCluster
	if err := c.ShouldBindJSON(&req); err != nil {
		types.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	if err := svc.CreateCluster(&req); err != nil {
		types.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	types.Success(c, req)
}

// ConnectK8SClusterHandler 连接K8s集群
// @Summary 连接K8s集群
// @Description 测试连接到K8s集群
// @Tags k8s
// @Produce json
// @Param id path int true "集群ID"
// @Success 200 {object} map[string]string
// @Failure 400 {object} map[string]string
// @Failure 500 {object} map[string]string
// @Router /api/k8s/clusters/{id}/connect [post]
func ConnectK8SClusterHandler(c *gin.Context, svc *service.K8SService) {
	idStr := c.Param("id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		types.Error(c, http.StatusBadRequest, "invalid id format")
		return
	}

	if err := svc.TestConnection(uint(id)); err != nil {
		types.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	types.Success(c, gin.H{"message": "connection successful"})
}

// ListPodsHandler 获取Pod列表
// @Summary 获取Pod列表
// @Description 获取K8s集群中的Pod列表
// @Tags k8s
// @Produce json
// @Param id path int true "集群ID"
// @Param namespace query string false "命名空间" default(default)
// @Success 200 {array} types.PodInfo
// @Failure 400 {object} map[string]string
// @Failure 500 {object} map[string]string
// @Router /api/k8s/clusters/{id}/pods [get]
func ListPodsHandler(c *gin.Context, svc *service.K8SService) {
	idStr := c.Param("id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		types.Error(c, http.StatusBadRequest, "invalid id format")
		return
	}

	namespace := c.Query("namespace")
	if namespace == "" {
		namespace = "default"
	}

	pods, err := svc.ListPods(uint(id), namespace, c.Query("abnormal") == "true")
	if err != nil {
		types.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	types.Success(c, pods)
}

// RegisterK8SRoutes 注册K8s相关路由
func RegisterK8SRoutes(r *gin.Engine, svc *service.K8SService) {
	g := r.Group("/api/k8s")
	{
		clusters := g.Group("/clusters")
		{
			// 创建K8s集群
			clusters.POST("", func(c *gin.Context) {
				CreateK8SClusterHandler(c, svc)
			})

			// 获取集群列表
			clusters.GET("", func(c *gin.Context) {
				ListClustersHandler(c, svc)
			})

			// 多集群健康摘要：一行一个集群（问「哪个集群有问题」不用逐个拉 overview）
			clusters.GET("/health", func(c *gin.Context) {
				list, err := svc.ListClusterHealth()
				if err != nil {
					c.JSON(200, gin.H{"code": 500, "message": err.Error()})
					return
				}
				c.JSON(200, gin.H{"code": 200, "message": "success", "data": list})
			})

			// 根据ID获取集群
			clusters.GET("/:id", func(c *gin.Context) {
				GetClusterByIDHandler(c, svc)
			})

			// 更新集群
			clusters.PUT("/:id", func(c *gin.Context) {
				UpdateClusterHandler(c, svc)
			})

			// 测试连接K8s集群
			clusters.POST("/:id/connect", func(c *gin.Context) {
				ConnectK8SClusterHandler(c, svc)
			})

			// 获取Pod列表
			// 命名空间列表（下拉用）
			clusters.GET("/:id/namespaces", func(c *gin.Context) {
				id, err := strconv.Atoi(c.Param("id"))
				if err != nil {
					types.Error(c, http.StatusBadRequest, "invalid id format")
					return
				}
				list, err := svc.ListNamespaces(uint(id))
				if err != nil {
					types.Error(c, http.StatusInternalServerError, err.Error())
					return
				}
				types.Success(c, list)
			})
			// 修改配置字典（覆盖式：data 里没有的键会被删除）
			clusters.PUT("/:id/configmaps/:name", func(c *gin.Context) {
				if !requireCap(c) {
					return
				}
				id, err := strconv.Atoi(c.Param("id"))
				if err != nil {
					types.Error(c, http.StatusBadRequest, "invalid id format")
					return
				}
				var body struct {
					Data   map[string]string `json:"data"`
					DryRun bool              `json:"dry_run"`
				}
				if err := c.ShouldBindJSON(&body); err != nil {
					types.Error(c, http.StatusBadRequest, "请求体不合法: "+err.Error())
					return
				}
				ns := c.Query("namespace")
				ch, err := svc.UpdateConfigMap(uint(id), ns, c.Param("name"), body.Data, body.DryRun)
				result := "success"
				if err != nil {
					result = "failed"
				}
				detail := ""
				if ch != nil {
					detail = fmt.Sprintf("新增=%v 修改=%v 删除=%v 应用=%v", ch.Added, ch.Updated, ch.Removed, ch.Applied)
				}
				audit(c, service.ActionConfigMapUpdate, "configmap", c.Param("name"), detail, result, uint(id), 0, ns)
				if err != nil {
					types.Error(c, http.StatusInternalServerError, err.Error())
					return
				}
				types.Success(c, ch)
			})

			// 修改密钥（按键合并：set 写入、remove 删除；值只进不出）
			clusters.PUT("/:id/secrets/:name", func(c *gin.Context) {
				if !requireCap(c) {
					return
				}
				id, err := strconv.Atoi(c.Param("id"))
				if err != nil {
					types.Error(c, http.StatusBadRequest, "invalid id format")
					return
				}
				var body struct {
					Set    map[string]string `json:"set"`
					Remove []string          `json:"remove"`
					DryRun bool              `json:"dry_run"`
				}
				if err := c.ShouldBindJSON(&body); err != nil {
					types.Error(c, http.StatusBadRequest, "请求体不合法: "+err.Error())
					return
				}
				ns := c.Query("namespace")
				ch, err := svc.UpdateSecret(uint(id), ns, c.Param("name"), body.Set, body.Remove, body.DryRun)
				result := "success"
				if err != nil {
					result = "failed"
				}
				detail := ""
				if ch != nil {
					detail = fmt.Sprintf("新增=%v 修改=%v 删除=%v 应用=%v", ch.Added, ch.Updated, ch.Removed, ch.Applied)
				}
				audit(c, service.ActionSecretUpdate, "secret", c.Param("name"), detail, result, uint(id), 0, ns)
				if err != nil {
					types.Error(c, http.StatusInternalServerError, err.Error())
					return
				}
				types.Success(c, ch)
			})

			// 自动伸缩配置
			clusters.GET("/:id/hpas", func(c *gin.Context) {
				id, err := strconv.Atoi(c.Param("id"))
				if err != nil {
					types.Error(c, http.StatusBadRequest, "invalid id format")
					return
				}
				list, err := svc.ListHPAs(uint(id), c.Query("namespace"))
				if err != nil {
					types.Error(c, http.StatusInternalServerError, err.Error())
					return
				}
				types.Success(c, list)
			})

			// 调整 HPA（min/max 副本 + CPU 阈值）
			clusters.PUT("/:id/hpas/:name", func(c *gin.Context) {
				id, err := strconv.Atoi(c.Param("id"))
				if err != nil {
					types.Error(c, http.StatusBadRequest, "invalid id format")
					return
				}
				var req service.HPAUpdateRequest
				if err := c.ShouldBindJSON(&req); err != nil {
					types.Error(c, http.StatusBadRequest, err.Error())
					return
				}
				ns := req.Namespace
				if ns == "" {
					ns = c.Query("namespace")
				}
				if ns == "" {
					ns = "default"
				}
				res, err := svc.UpdateHPA(uint(id), ns, c.Param("name"), req)
				if err != nil {
					types.Error(c, http.StatusBadRequest, err.Error())
					return
				}
				audit(c, "hpa.update", "hpa", c.Param("name"), res.Message, "success", uint(id), 0, ns)
				types.Success(c, res)
			})

			// 调整副本数（Deployment / StatefulSet）
			clusters.POST("/:id/workloads/:kind/:name/scale", func(c *gin.Context) {
				if !requireCap(c) {
					return
				}
				id, err := strconv.Atoi(c.Param("id"))
				if err != nil {
					types.Error(c, http.StatusBadRequest, "invalid id format")
					return
				}
				var body struct {
					Replicas int32 `json:"replicas"`
					DryRun   bool  `json:"dry_run"`
				}
				if err := c.ShouldBindJSON(&body); err != nil {
					types.Error(c, http.StatusBadRequest, "请求体不合法: "+err.Error())
					return
				}
				ns := c.Query("namespace")
				res, err := svc.ScaleWorkload(uint(id), ns, c.Param("kind"), c.Param("name"), body.Replicas, body.DryRun)
				result := "success"
				detail := ""
				if err != nil {
					result = "failed"
					detail = err.Error()
				} else {
					detail = fmt.Sprintf("%s/%s 副本 %d → %d 应用=%v", ns, res.Name, res.Previous, res.Desired, res.Applied)
				}
				audit(c, service.ActionWorkloadScale, c.Param("kind"), c.Param("name"), detail, result, uint(id), 0, ns)
				if err != nil {
					types.Error(c, http.StatusInternalServerError, err.Error())
					return
				}
				types.Success(c, res)
			})

			// 资源 requests / limits：查看
			clusters.GET("/:id/workloads/:kind/:name/resources", func(c *gin.Context) {
				id, err := strconv.Atoi(c.Param("id"))
				if err != nil {
					types.Error(c, http.StatusBadRequest, "invalid id format")
					return
				}
				res, err := svc.GetWorkloadResources(uint(id), c.Query("namespace"), c.Param("kind"), c.Param("name"))
				if err != nil {
					types.Error(c, http.StatusInternalServerError, err.Error())
					return
				}
				types.Success(c, res)
			})

			// 资源 requests / limits：修改
			clusters.PUT("/:id/workloads/:kind/:name/resources", func(c *gin.Context) {
				if !requireCap(c) {
					return
				}
				id, err := strconv.Atoi(c.Param("id"))
				if err != nil {
					types.Error(c, http.StatusBadRequest, "invalid id format")
					return
				}
				var body struct {
					Containers []service.ResourceEdit `json:"containers"`
					DryRun     bool                   `json:"dry_run"`
				}
				if err := c.ShouldBindJSON(&body); err != nil {
					types.Error(c, http.StatusBadRequest, "请求体不合法: "+err.Error())
					return
				}
				if len(body.Containers) == 0 {
					types.Error(c, http.StatusBadRequest, "没有要修改的容器")
					return
				}
				ns := c.Query("namespace")
				res, err := svc.UpdateWorkloadResources(uint(id), ns, c.Param("kind"), c.Param("name"), body.Containers, body.DryRun)
				result := "success"
				detail := ""
				if err != nil {
					result = "failed"
					detail = err.Error()
				} else {
					detail = fmt.Sprintf("%s/%s %v 应用=%v", ns, c.Param("name"), res.Changed, res.Applied)
				}
				audit(c, service.ActionWorkloadResources, c.Param("kind"), c.Param("name"), detail, result, uint(id), 0, ns)
				if err != nil {
					types.Error(c, http.StatusInternalServerError, err.Error())
					return
				}
				types.Success(c, res)
			})

			// 集群概览（详情页仪表盘：一次拿全节点/负载/用量/事件）
			clusters.GET("/:id/overview", func(c *gin.Context) {
				id, err := strconv.Atoi(c.Param("id"))
				if err != nil {
					types.Error(c, http.StatusBadRequest, "invalid id format")
					return
				}
				ov, err := svc.GetClusterOverview(uint(id))
				if err != nil {
					types.Error(c, http.StatusInternalServerError, err.Error())
					return
				}
				types.Success(c, ov)
			})

			// 定时任务
			clusters.GET("/:id/cronjobs", func(c *gin.Context) {
				id, err := strconv.Atoi(c.Param("id"))
				if err != nil {
					types.Error(c, http.StatusBadRequest, "invalid id format")
					return
				}
				list, err := svc.ListCronJobs(uint(id), c.Query("namespace"))
				if err != nil {
					types.Error(c, http.StatusInternalServerError, err.Error())
					return
				}
				types.Success(c, list)
			})

			// Job 运行记录（?cronjob=名字 只看某个定时任务；?limit=10 只取最近几条）
			clusters.GET("/:id/jobs", func(c *gin.Context) {
				id, err := strconv.Atoi(c.Param("id"))
				if err != nil {
					types.Error(c, http.StatusBadRequest, "invalid id format")
					return
				}
				limit, _ := strconv.Atoi(c.DefaultQuery("limit", "20"))
				list, err := svc.ListJobs(uint(id), c.Query("namespace"), c.Query("cronjob"), c.Query("status"), limit)
				if err != nil {
					types.Error(c, http.StatusInternalServerError, err.Error())
					return
				}
				types.Success(c, list)
			})

			// 配置字典
			clusters.GET("/:id/configmaps", func(c *gin.Context) {
				id, err := strconv.Atoi(c.Param("id"))
				if err != nil {
					types.Error(c, http.StatusBadRequest, "invalid id format")
					return
				}
				list, err := svc.ListConfigMaps(uint(id), c.Query("namespace"))
				if err != nil {
					types.Error(c, http.StatusInternalServerError, err.Error())
					return
				}
				types.Success(c, list)
			})
			clusters.GET("/:id/configmaps/:name", func(c *gin.Context) {
				id, err := strconv.Atoi(c.Param("id"))
				if err != nil {
					types.Error(c, http.StatusBadRequest, "invalid id format")
					return
				}
				d, err := svc.GetConfigMap(uint(id), c.Query("namespace"), c.Param("name"))
				if err != nil {
					types.Error(c, http.StatusInternalServerError, err.Error())
					return
				}
				types.Success(c, d)
			})

			// Secret（只给键名，不返回值）
			clusters.GET("/:id/secrets", func(c *gin.Context) {
				id, err := strconv.Atoi(c.Param("id"))
				if err != nil {
					types.Error(c, http.StatusBadRequest, "invalid id format")
					return
				}
				list, err := svc.ListSecrets(uint(id), c.Query("namespace"))
				if err != nil {
					types.Error(c, http.StatusInternalServerError, err.Error())
					return
				}
				types.Success(c, list)
			})
			clusters.GET("/:id/secrets/:name", func(c *gin.Context) {
				id, err := strconv.Atoi(c.Param("id"))
				if err != nil {
					types.Error(c, http.StatusBadRequest, "invalid id format")
					return
				}
				d, err := svc.GetSecret(uint(id), c.Query("namespace"), c.Param("name"))
				if err != nil {
					types.Error(c, http.StatusInternalServerError, err.Error())
					return
				}
				types.Success(c, d)
			})

			// 存储卷声明
			clusters.GET("/:id/pvcs", func(c *gin.Context) {
				id, err := strconv.Atoi(c.Param("id"))
				if err != nil {
					types.Error(c, http.StatusBadRequest, "invalid id format")
					return
				}
				list, err := svc.ListPVCs(uint(id), c.Query("namespace"), c.Query("status"))
				if err != nil {
					types.Error(c, http.StatusInternalServerError, err.Error())
					return
				}
				types.Success(c, list)
			})

			// 集群节点视图
			clusters.GET("/:id/nodes", func(c *gin.Context) {
				id, err := strconv.Atoi(c.Param("id"))
				if err != nil {
					types.Error(c, http.StatusBadRequest, "invalid id format")
					return
				}
				list, err := svc.ListNodes(uint(id))
				if err != nil {
					types.Error(c, http.StatusInternalServerError, err.Error())
					return
				}
				types.Success(c, list)
			})

			// 集群事件中心
			clusters.GET("/:id/events", func(c *gin.Context) {
				id, err := strconv.Atoi(c.Param("id"))
				if err != nil {
					types.Error(c, http.StatusBadRequest, "invalid id format")
					return
				}
				limit, _ := strconv.Atoi(c.DefaultQuery("limit", "200"))
				workload := strings.TrimSpace(c.Query("workload"))
				list, err := svc.ListEvents(uint(id), c.Query("namespace"), workload, c.Query("type"), limit)
				if err != nil {
					types.Error(c, http.StatusInternalServerError, err.Error())
					return
				}
				types.Success(c, list)
			})

			// 解析 kubeconfig：把粘贴的内容转成接入字段（不落库、不保存，只回填表单）
			clusters.POST("/parse-kubeconfig", func(c *gin.Context) {
				var body struct {
					Content string `json:"content"`
				}
				if err := c.ShouldBindJSON(&body); err != nil {
					types.Error(c, http.StatusBadRequest, "请求体不合法: "+err.Error())
					return
				}
				res, err := svc.ParseKubeconfig(body.Content)
				if err != nil {
					types.Error(c, http.StatusBadRequest, err.Error())
					return
				}
				types.Success(c, res)
			})

			// 工作负载视角：按 Deployment/StatefulSet/DaemonSet 汇总副本 + 指标
			clusters.GET("/:id/workloads", func(c *gin.Context) {
				id, err := strconv.Atoi(c.Param("id"))
				if err != nil {
					types.Error(c, http.StatusBadRequest, "invalid id format")
					return
				}
				// 不带 page 参数时保持旧行为（数组），带上就返回分页 + 统计
				if c.Query("page") == "" && c.Query("keyword") == "" && c.Query("status") == "" {
					list, err := svc.ListWorkloads(uint(id), c.Query("namespace"))
					if err != nil {
						types.Error(c, http.StatusInternalServerError, err.Error())
						return
					}
					types.Success(c, list)
					return
				}
				page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
				size, _ := strconv.Atoi(c.DefaultQuery("size", "20"))
				rows, total, stats, err := svc.ListWorkloadsFiltered(
					uint(id), c.Query("namespace"), c.Query("keyword"), c.Query("status"), c.Query("sort"), page, size)
				if err != nil {
					types.Error(c, http.StatusInternalServerError, err.Error())
					return
				}
				types.Success(c, gin.H{"total": total, "records": rows, "stats": stats})
			})

			// 交互式终端（WebSocket + TTY）
			clusters.GET("/:id/pods/:pod/terminal", func(c *gin.Context) { TerminalHandler(c, svc) })

			// 下载容器内文件/目录（tar 流）
			clusters.GET("/:id/pods/:pod/download", func(c *gin.Context) { DownloadHandler(c, svc) })

			// 上传文件到容器
			clusters.POST("/:id/pods/:pod/upload", func(c *gin.Context) { UploadHandler(c, svc) })
			// 容器内执行命令（非交互，一次一条）
			clusters.POST("/:id/pods/:pod/exec", func(c *gin.Context) {
				id, err := strconv.Atoi(c.Param("id"))
				if err != nil {
					types.Error(c, http.StatusBadRequest, "invalid id format")
					return
				}
				var req struct {
					Container string `json:"container"`
					Command   string `json:"command"`
				}
				if err := c.ShouldBindJSON(&req); err != nil {
					types.Error(c, http.StatusBadRequest, err.Error())
					return
				}
				res, err := svc.ExecPod(uint(id), c.Query("namespace"), c.Param("pod"), req.Container, req.Command)
				if err != nil {
					types.Error(c, http.StatusInternalServerError, err.Error())
					return
				}
				types.Success(c, res)
			})

			// 工作负载滚动重启（Deployment/StatefulSet/DaemonSet）
			clusters.POST("/:id/workloads/:kind/:name/restart", func(c *gin.Context) {
				id, err := strconv.Atoi(c.Param("id"))
				if err != nil {
					types.Error(c, http.StatusBadRequest, "invalid id format")
					return
				}
				msg, err := svc.RestartWorkload(uint(id), c.Query("namespace"), c.Param("kind"), c.Param("name"))
				result := "success"
				if err != nil {
					result = "failed"
				}
				audit(c, service.ActionWorkloadRestart, "workload", c.Param("kind")+"/"+c.Param("name"),
					"重启工作负载 "+c.Query("namespace")+"/"+c.Param("name"), result, uint(id), 0, c.Query("namespace"))
				if err != nil {
					types.Error(c, http.StatusInternalServerError, err.Error())
					return
				}
				types.Success(c, map[string]interface{}{"message": msg})
			})
			// 诊断上下文包：服务端组装现场（工作负载/Pod/事件/日志尾），小马直接消费
			clusters.GET("/:id/diagnose-context", func(c *gin.Context) {
				id, err := strconv.Atoi(c.Param("id"))
				if err != nil {
					types.Error(c, http.StatusBadRequest, "invalid id format")
					return
				}
				ctx, err := svc.BuildDiagnosisContext(uint(id), c.Query("namespace"), c.Query("workload"), c.Query("kind"), c.Query("pod"))
				if err != nil {
					types.Error(c, http.StatusInternalServerError, err.Error())
					return
				}
				types.Success(c, ctx)
			})
			// Pod 事件
			clusters.GET("/:id/pods/:pod/events", func(c *gin.Context) {
				id, err := strconv.Atoi(c.Param("id"))
				if err != nil {
					types.Error(c, http.StatusBadRequest, "invalid id format")
					return
				}
				list, err := svc.ListPodEvents(uint(id), c.Query("namespace"), c.Param("pod"), 0)
				if err != nil {
					types.Error(c, http.StatusInternalServerError, err.Error())
					return
				}
				types.Success(c, list)
			})

			// Pod 日志（previous=true 取上一次容器）
			clusters.GET("/:id/pods/:pod/logs", func(c *gin.Context) {
				id, err := strconv.Atoi(c.Param("id"))
				if err != nil {
					types.Error(c, http.StatusBadRequest, "invalid id format")
					return
				}
				tail, _ := strconv.ParseInt(c.DefaultQuery("tail", "500"), 10, 64)
				since, _ := strconv.ParseInt(c.DefaultQuery("since", "0"), 10, 64)
				previous := c.Query("previous") == "true"
				now := time.Now().Unix()
				text, err := svc.PodLogs(uint(id), c.Query("namespace"), c.Param("pod"), c.Query("container"), tail, previous, since)
				if err != nil {
					types.Error(c, http.StatusInternalServerError, err.Error())
					return
				}
				types.Success(c, map[string]interface{}{"content": text, "previous": previous, "since": now})
			})
			// 某个工作负载下的 Pod（kind 传 Deployment/StatefulSet/DaemonSet）
			clusters.GET("/:id/workloads/:kind/:name/pods", func(c *gin.Context) {
				id, err := strconv.Atoi(c.Param("id"))
				if err != nil {
					types.Error(c, http.StatusBadRequest, "invalid id format")
					return
				}
				page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
				size, _ := strconv.Atoi(c.DefaultQuery("size", "10"))
				list, total, err := svc.ListWorkloadPods(uint(id), c.Query("namespace"), c.Param("kind"), c.Param("name"), c.Query("keyword"), c.Query("abnormal") == "true", page, size)
				if err != nil {
					types.Error(c, http.StatusInternalServerError, err.Error())
					return
				}
				types.PageSuccess(c, total, list)
			})
			clusters.GET("/:id/pods", func(c *gin.Context) {
				ListPodsHandler(c, svc)
			})

			// 删除指定 Pod（控制器会重建）
			clusters.DELETE("/:id/pods/:namespace/:name", func(c *gin.Context) {
				if !requireCap(c) {
					return
				}
				DeletePodHandler(c, svc)
			})

			// 滚动重启 Deployment
			clusters.POST("/:id/deployments/:name/restart", func(c *gin.Context) {
				RestartDeploymentHandler(c, svc)
			})

			// 读 Deployment 状态（验证重启是否生效）
			clusters.GET("/:id/deployments/:name", func(c *gin.Context) {
				GetDeploymentHandler(c, svc)
			})

			// 删除集群
			clusters.DELETE("/:id", func(c *gin.Context) {
				DeleteClusterHandler(c, svc)
			})
		}
	}
}

// DeletePodHandler 删除指定 Pod（控制器会重建，等于重启这个副本）
func DeletePodHandler(c *gin.Context, svc *service.K8SService) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		types.Error(c, http.StatusBadRequest, "invalid id format")
		return
	}
	name := c.Param("name")
	if name == "" {
		types.Error(c, http.StatusBadRequest, "pod name is required")
		return
	}
	namespace := c.Param("namespace")
	if namespace == "" {
		namespace = c.DefaultQuery("namespace", "default")
	}

	res, err := svc.DeletePodChecked(uint(id), namespace, name)
	result := "success"
	detail := ""
	if err != nil {
		result = "failed"
		detail = err.Error()
	} else {
		detail = fmt.Sprintf("owner=%s 会重建=%v", res.Owner, res.WillRecreate)
	}
	audit(c, service.ActionPodDelete, "pod", name, detail, result, uint(id), 0, namespace)
	if err != nil {
		types.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	types.Success(c, res)
}

// RestartDeploymentHandler 滚动重启 Deployment（打 restartedAt 注解）
func RestartDeploymentHandler(c *gin.Context, svc *service.K8SService) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		types.Error(c, http.StatusBadRequest, "invalid id format")
		return
	}
	name := c.Param("name")
	if name == "" {
		types.Error(c, http.StatusBadRequest, "deployment name is required")
		return
	}
	namespace := c.DefaultQuery("namespace", "default")

	stamp, err := svc.RestartDeployment(uint(id), namespace, name)
	if err != nil {
		types.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	types.Success(c, map[string]interface{}{
		"deployment": name, "namespace": namespace, "restarted_at": stamp,
	})
}

// GetDeploymentHandler 读 Deployment 状态（重启验证用）
func GetDeploymentHandler(c *gin.Context, svc *service.K8SService) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		types.Error(c, http.StatusBadRequest, "invalid id format")
		return
	}
	name := c.Param("name")
	if name == "" {
		types.Error(c, http.StatusBadRequest, "deployment name is required")
		return
	}
	namespace := c.DefaultQuery("namespace", "default")

	d, err := svc.GetDeployment(uint(id), namespace, name)
	if err != nil {
		types.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	types.Success(c, d)
}
