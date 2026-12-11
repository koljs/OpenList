package guangya

import (
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/OpenListTeam/OpenList/v4/drivers/base"
	"github.com/OpenListTeam/OpenList/v4/internal/op"
	"github.com/aliyun/aliyun-oss-go-sdk/oss"
	"github.com/go-resty/resty/v2"
	"github.com/google/uuid"
	jsoniter "github.com/json-iterator/go"
	"github.com/skip2/go-qrcode"
)

const (
	apiBaseUrl     = "https://api.guangyapan.com"
	accountBaseUrl = "https://account.guangyapan.com"
	// 官方 Skill 专属 client_id (guangyapan-drive SDK, 与 Agent 协议一致)
	clientId     = "atcFkeidp8ndm9yC"
	sdkVersion   = "guangyapan-drive/1.0.3"
	sdkVersionC  = "28"
	platformVer  = "13"
	agentName    = "OpenList"
	skillWebUA   = "AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36"
	oauthDNSUUID = "6ba7b8109dad11d180b400c04fd430c8" // RFC 4122 DNS namespace
)

// Token 状态管理
type tokenManager struct {
	mu           sync.Mutex
	token        string
	refreshToken string
	expiresAt    time.Time
}

// generateDeviceId 按 Skill 规则生成确定性设备ID:
// UUIDv5(namespace=DNS, name="guangyapan-drive:{agentName}"), 同一 agentName 恒定不变
func generateDeviceId() string {
	ns, err := uuid.Parse(oauthDNSUUID)
	if err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return uuid.NewSHA1(ns, []byte("guangyapan-drive:"+agentName)).String()
}

// commonHeaders 官方 Skill (Agent) 公共请求头
func commonHeaders() map[string]string {
	agent := url.PathEscape(agentName)
	return map[string]string{
		"Accept":             "application/json",
		"Content-Type":       "application/json",
		"User-Agent":         fmt.Sprintf("Mozilla/5.0 (X11; %s) %s %s", agent, skillWebUA, sdkVersion),
		"x-device-name":      agent,
		"x-device-model":     agent,
		"x-platform-version": platformVer,
		"dt":                 platformVer,
		"av":                 "1.0.3",
		"vc":                 sdkVersionC,
		"x-client-id":        clientId,
	}
}

// skillAgentHeaders Skill 头 + 设备ID (设备ID 在 UUIDv5 格式时才携带, 与 Skill 行为一致)
func skillAgentHeaders(deviceId string) map[string]string {
	headers := commonHeaders()
	headers["did"] = deviceId
	headers["x-device-id"] = deviceId
	return headers
}

// 请求封装 (带自动刷新)
func (d *GuangYa) request(method, baseUrl, path string, callback base.ReqCallback, out interface{}) error {
	// 确保 Token 有效
	if err := d.ensureValidToken(); err != nil {
		return err
	}

	u := baseUrl + path
	req := base.RestyClient.R()

	d.tokenMu.mu.Lock()
	token := d.tokenMu.token
	d.tokenMu.mu.Unlock()

	// Skill 公共头 + 设备头 + 认证头
	headers := skillAgentHeaders(d.DeviceId)
	headers["Authorization"] = "Bearer " + token
	req.SetHeaders(headers)

	var r Resp
	req.SetResult(&r)

	if callback != nil {
		callback(req)
	}

	resp, err := req.Execute(method, u)
	if err != nil {
		return err
	}

	// 如果返回 401，尝试刷新 Token 并重试
	if resp.StatusCode() == 401 {
		if err := d.refreshToken(); err != nil {
			return errors.New("Token expired and refresh failed: " + err.Error())
		}
		// 重试请求
		return d.request(method, baseUrl, path, callback, out)
	}

	if !resp.IsSuccess() {
		return errors.New("HTTP error: " + resp.Status())
	}

	if r.Msg != "success" && r.Msg != "" {
		return errors.New(r.Msg)
	}

	if out != nil && r.Data != nil {
		marshal, err := jsoniter.Marshal(r.Data)
		if err != nil {
			return err
		}
		err = jsoniter.Unmarshal(marshal, out)
		if err != nil {
			return err
		}
	}

	return nil
}

// 确保 Token 有效
func (d *GuangYa) ensureValidToken() error {
	d.tokenMu.mu.Lock()
	defer d.tokenMu.mu.Unlock()

	// 如果 Token 为空或即将过期（提前 5 分钟刷新），则刷新
	if d.tokenMu.token == "" || time.Now().Add(5*time.Minute).After(d.tokenMu.expiresAt) {
		return d.doRefreshToken()
	}
	return nil
}

// 刷新 Token
func (d *GuangYa) refreshToken() error {
	d.tokenMu.mu.Lock()
	defer d.tokenMu.mu.Unlock()
	return d.doRefreshToken()
}

// 执行刷新 Token
func (d *GuangYa) doRefreshToken() error {
	if d.RefreshToken == "" {
		return errors.New("RefreshToken not configured")
	}

	req := base.RestyClient.R()
	// Skill refresh 请求规范: agentHeaders + x-sdk-version/x-protocol-version/x-action
	headers := skillAgentHeaders(d.DeviceId)
	headers["x-sdk-version"] = sdkVersion
	headers["x-protocol-version"] = "301"
	headers["x-action"] = "401"
	req.SetHeaders(headers)

	req.SetBody(map[string]interface{}{
		"grant_type":    "refresh_token",
		"refresh_token": d.RefreshToken,
		"client_id":     clientId,
	})

	var tokenResp TokenResp
	req.SetResult(&tokenResp)

	resp, err := req.Post(accountBaseUrl + "/v1/auth/token")
	if err != nil {
		return err
	}

	if !resp.IsSuccess() || tokenResp.AccessToken == "" {
		body := string(resp.Body())
		// 检测 refresh_token 失效，给出明确提示
		if strings.Contains(body, "invalid_grant") || tokenResp.Error == "invalid_grant" {
			return errors.New("RefreshToken 已失效, 请编辑存储并重新扫码授权获取新的 RefreshToken。详情: " + body)
		}
		return errors.New("Token refresh failed: " + resp.Status() + " - " + body)
	}

	// 更新 Token 状态
	d.tokenMu.token = tokenResp.AccessToken
	d.tokenMu.expiresAt = time.Now().Add(time.Duration(tokenResp.ExpiresIn) * time.Second)

	// 如果返回了新的 RefreshToken (轮换机制), 更新并持久化到存储配置
	tokenChanged := false
	if tokenResp.RefreshToken != "" && tokenResp.RefreshToken != d.RefreshToken {
		d.RefreshToken = tokenResp.RefreshToken
		d.tokenMu.refreshToken = tokenResp.RefreshToken
		tokenChanged = true
	}
	if d.Token != tokenResp.AccessToken {
		d.Token = tokenResp.AccessToken
		tokenChanged = true
	}
	if tokenChanged {
		op.MustSaveDriverStorage(d)
	}

	return nil
}

// ===================== 设备码扫码授权 (OAuth2 Device Authorization Grant) =====================

// getDeviceCode 获取设备码与二维码链接
func (d *GuangYa) getDeviceCode() (*DeviceCodeResp, error) {
	req := base.RestyClient.R()
	req.SetHeaders(skillAgentHeaders(d.DeviceId))

	req.SetBody(map[string]string{
		"scope":     "user",
		"client_id": clientId,
	})

	var resp DeviceCodeResp
	req.SetResult(&resp)

	r, err := req.Post(accountBaseUrl + "/v1/auth/device/code")
	if err != nil {
		return nil, err
	}
	if !r.IsSuccess() {
		return nil, errors.New("获取设备码失败: " + r.Status() + " - " + string(r.Body()))
	}
	if resp.DeviceCode == "" || resp.VerificationURIComplete == "" {
		return nil, errors.New("获取设备码失败: " + string(r.Body()))
	}
	return &resp, nil
}

// pollDeviceCode 轮询设备码授权状态
func (d *GuangYa) pollDeviceCode(deviceCode string) (*TokenResp, error) {
	req := base.RestyClient.R()
	req.SetHeaders(skillAgentHeaders(d.DeviceId))

	req.SetBody(map[string]string{
		"grant_type":  "urn:ietf:params:oauth:grant-type:device_code",
		"device_code": deviceCode,
		"client_id":   clientId,
	})

	var tokenResp TokenResp
	req.SetResult(&tokenResp)

	r, err := req.Post(accountBaseUrl + "/v1/auth/token")
	if err != nil {
		return nil, err
	}
	// 无论 HTTP 状态码如何都解析 body (authorization_pending 时返回 4xx)
	if jsonErr := jsoniter.Unmarshal(r.Body(), &tokenResp); jsonErr != nil {
		return nil, errors.New("轮询扫码状态失败: " + r.Status() + " - " + string(r.Body()))
	}
	return &tokenResp, nil
}

// loginByQRCode 扫码授权登录 (189pc 模式: 二维码通过错误信息返回, 用户扫码后再次保存触发轮询)
func (d *GuangYa) loginByQRCode() error {
	// 二维码不存在或已过期, 重新生成
	if d.qrParam == nil || time.Now().After(d.qrExpireAt) {
		deviceCode, err := d.getDeviceCode()
		if err != nil {
			d.qrParam = nil
			return err
		}
		d.qrParam = deviceCode
		expiresIn := deviceCode.ExpiresIn
		if expiresIn <= 0 {
			expiresIn = 300
		}
		d.qrExpireAt = time.Now().Add(time.Duration(expiresIn) * time.Second)
		return d.genQRCode("请使用光鸭云盘App扫描二维码并确认授权, 然后再次点击保存完成登录")
	}

	// 轮询扫码状态
	tokenResp, err := d.pollDeviceCode(d.qrParam.DeviceCode)
	if err != nil {
		d.qrParam = nil
		return err
	}

	switch {
	case tokenResp.AccessToken != "":
		// 授权成功, 保存 token 并持久化
		d.tokenMu.token = tokenResp.AccessToken
		d.tokenMu.refreshToken = tokenResp.RefreshToken
		d.tokenMu.expiresAt = time.Now().Add(time.Duration(tokenResp.ExpiresIn) * time.Second)
		d.Token = tokenResp.AccessToken
		d.RefreshToken = tokenResp.RefreshToken
		d.qrParam = nil
		op.MustSaveDriverStorage(d)
		return nil
	case tokenResp.Error == "authorization_pending":
		// 等待扫码
		return d.genQRCode("二维码尚未扫描, 请使用光鸭云盘App扫描后再次点击保存")
	case tokenResp.Error == "slow_down":
		return d.genQRCode("操作过于频繁, 请稍后再次点击保存")
	case tokenResp.Error == "expired_token":
		// 二维码过期, 重新生成
		d.qrParam = nil
		return d.loginByQRCode()
	default:
		d.qrParam = nil
		if tokenResp.ErrorDescription != "" {
			return errors.New("扫码授权失败: " + tokenResp.Error + " - " + tokenResp.ErrorDescription)
		}
		return errors.New("扫码授权失败: " + tokenResp.Error)
	}
}

// genQRCode 生成二维码错误信息 (复用 OpenList 189pc 驱动模式)
func (d *GuangYa) genQRCode(stateText string) error {
	png, err := qrcode.Encode(d.qrParam.VerificationURIComplete, qrcode.Medium, 256)
	if err != nil {
		return fmt.Errorf("生成二维码失败: %v, 请手动打开链接: %s", err, d.qrParam.VerificationURIComplete)
	}
	qrBase64 := base64.StdEncoding.EncodeToString(png)
	qrPage := fmt.Sprintf(`<body>
	state: %s
	<br><img src="data:image/png;base64,%s"/>
	<br>Or open this URL: <a href="%s">%s</a>
</body>`, stateText, qrBase64, d.qrParam.VerificationURIComplete, d.qrParam.VerificationURIComplete)
	return fmt.Errorf("need scan: \n%s", qrPage)
}

// ===================== 业务 API (官方 Skill 规范协议) =====================

// API 请求 (api.guangyapan.com)
func (d *GuangYa) apiRequest(method, path string, callback base.ReqCallback, out interface{}) error {
	return d.request(method, apiBaseUrl, path, callback, out)
}

// 获取文件列表
func (d *GuangYa) getFileList(parentId string, page int) ([]FileInfo, error) {
	var resp FileListResp
	err := d.apiRequest(http.MethodPost, "/userres/v1/file/get_file_list", func(req *resty.Request) {
		req.SetBody(FileListReq{
			ParentId:          parentId,
			Page:              page,
			PageSize:          50,
			DirType:           0,
			OrderBy:           3,
			SortType:          1,
			FileTypes:         []int{},
			ResType:           0,
			NeedPlayRecord:    false,
			NeedSubFolderStat: true,
		})
	}, &resp)
	if err != nil {
		return nil, err
	}
	return resp.List, nil
}

// 获取下载链接 (同时返回 CDN 加速令牌, 参考 guangya-pan-android DownloadResp)
func (d *GuangYa) getDownloadUrl(fileId string) (*DownloadResp, error) {
	var resp DownloadResp
	err := d.apiRequest(http.MethodPost, "/userres/v1/get_res_download_url", func(req *resty.Request) {
		req.SetBody(DownloadReq{
			RequestId: "",
			FileId:    fileId,
		})
	}, &resp)
	if err != nil {
		return nil, err
	}
	if resp.SignedURL == "" {
		return nil, errors.New("获取下载链接失败: signedURL 为空")
	}
	return &resp, nil
}

// 获取资产信息
func (d *GuangYa) getAssets() (*AssetsResp, error) {
	var resp AssetsResp
	err := d.apiRequest(http.MethodPost, "/assets/v1/get_assets", func(req *resty.Request) {
		req.SetBody(map[string]interface{}{
			"needRights":      true,
			"needTrafficData": true,
		})
	}, &resp)
	if err != nil {
		return nil, err
	}
	return &resp, nil
}

// 获取用户信息
// App 端实测 (guangya-pan-android GuangYaApi.kt): account 域 /v1/user/me 不套
// {code,msg,data} 信封, 200 响应体直接是 {"sub":..,"name":..,"phone_number":..}。
// 旧信封解析会导致 data 恒为 null。此处优先裸解析, 兼容回退信封格式。
func (d *GuangYa) getUserInfo() (*UserInfo, error) {
	u := accountBaseUrl + "/v1/user/me"
	req := base.RestyClient.R()

	d.tokenMu.mu.Lock()
	currentToken := d.tokenMu.token
	d.tokenMu.mu.Unlock()

	headers := skillAgentHeaders(d.DeviceId)
	headers["Authorization"] = "Bearer " + currentToken
	headers["accessToken"] = currentToken
	req.SetHeaders(headers)

	resp, err := req.Execute(http.MethodGet, u)
	if err != nil {
		return nil, err
	}
	if !resp.IsSuccess() {
		return nil, errors.New("获取用户信息失败: " + resp.Status())
	}

	// 优先按裸对象解析
	var user UserInfo
	if err := jsoniter.Unmarshal(resp.Body(), &user); err == nil && user.Sub != "" {
		return &user, nil
	}
	// 回退: 信封格式
	var r Resp
	if err := jsoniter.Unmarshal(resp.Body(), &r); err == nil && r.Data != nil {
		var u2 UserInfo
		if marshal, err := jsoniter.Marshal(r.Data); err == nil && jsoniter.Unmarshal(marshal, &u2) == nil && u2.Sub != "" {
			return &u2, nil
		}
	}
	return nil, errors.New("获取用户信息失败: 无法解析响应: " + string(resp.Body()))
}

// 新建文件夹
func (d *GuangYa) createDir(parentId, dirName string) (*CreateDirResp, error) {
	var resp CreateDirResp
	err := d.apiRequest(http.MethodPost, "/userres/v1/file/create_dir", func(req *resty.Request) {
		req.SetBody(CreateDirReq{
			FailIfNameExist: false,
			ParentId:        parentId,
			DirName:         dirName,
		})
	}, &resp)
	if err != nil {
		return nil, err
	}
	return &resp, nil
}

// 重命名文件
func (d *GuangYa) renameFile(fileId, newName string) error {
	return d.apiRequest(http.MethodPost, "/userres/v1/file/rename", func(req *resty.Request) {
		req.SetBody(RenameReq{
			NewName: newName,
			FileId:  fileId,
		})
	}, nil)
}

// 移动文件
func (d *GuangYa) moveFile(fileIds []string, parentId string) (string, error) {
	var resp MoveFileResp
	err := d.apiRequest(http.MethodPost, "/userres/v1/file/move_file", func(req *resty.Request) {
		req.SetBody(MoveFileReq{
			FileIds:  fileIds,
			ParentId: parentId,
		})
	}, &resp)
	if err != nil {
		return "", err
	}
	return resp.TaskId, nil
}

// 复制文件
func (d *GuangYa) copyFile(fileIds []string, parentId string) (string, error) {
	var resp CopyFileResp
	err := d.apiRequest(http.MethodPost, "/userres/v1/file/copy_file", func(req *resty.Request) {
		req.SetBody(CopyFileReq{
			FileIds:  fileIds,
			ParentId: parentId,
		})
	}, &resp)
	if err != nil {
		return "", err
	}
	return resp.TaskId, nil
}

// 删除文件
func (d *GuangYa) deleteFile(fileIds []string) (string, error) {
	var resp DeleteFileResp
	// Skill 未提供删除端点, 沿用 nd.biz 老路由 (官方 OpenList 驱动亦走此路由, 实测可用)
	err := d.apiRequest(http.MethodPost, "/nd.bizuserres.s/v1/file/delete_file", func(req *resty.Request) {
		req.SetBody(DeleteFileReq{
			FileIds: fileIds,
		})
	}, &resp)
	if err != nil {
		return "", err
	}
	return resp.TaskId, nil
}

// 获取任务状态
func (d *GuangYa) getTaskStatus(taskId string) (*TaskStatusResp, error) {
	var resp TaskStatusResp
	err := d.apiRequest(http.MethodPost, "/userres/v1/get_task_status", func(req *resty.Request) {
		req.SetBody(TaskStatusReq{
			TaskId: taskId,
		})
	}, &resp)
	if err != nil {
		return nil, err
	}
	return &resp, nil
}

// 等待任务完成
func (d *GuangYa) waitForTask(taskId string, timeout time.Duration) error {
	start := time.Now()
	for {
		if time.Since(start) > timeout {
			return errors.New("task timeout")
		}

		status, err := d.getTaskStatus(taskId)
		if err != nil {
			return err
		}

		// taskStatus: 1 进行中, 2 完成, 3 失败
		if status.TaskStatus == 2 {
			return nil
		}
		if status.TaskStatus == 3 {
			return errors.New("task failed")
		}

		time.Sleep(500 * time.Millisecond)
	}
}

// 获取上传凭证
func (d *GuangYa) getUploadCredential(fileSize int64, fileName, parentId, gcid string) (*UploadCredentialResp, error) {
	var resp UploadCredentialResp
	err := d.apiRequest(http.MethodPost, "/userres/v1/get_res_center_token", func(req *resty.Request) {
		req.SetBody(UploadCredentialReq{
			Res: UploadCredentialRes{
				FileSize: fileSize,
				Gcid:     gcid,
			},
			Name:     fileName,
			ParentId: parentId,
			Capacity: 2,
		})
	}, &resp)
	if err != nil {
		return nil, err
	}
	return &resp, nil
}

// 计算 Gcid (基于内容的哈希)
func computeGcid(data []byte) string {
	// Gcid 是基于文件内容的 SHA1 哈希
	h := sha1.New()
	h.Write(data)
	return hex.EncodeToString(h.Sum(nil))
}

// OSS 分片上传（使用阿里云 OSS SDK）
func (d *GuangYa) uploadToOSS(creds *UploadCredentialResp, data []byte) error {
	// 使用 STS Token 创建 OSS Client
	// endpoint 格式: https://oss-cn-qingdao.aliyuncs.com
	endpoint := "https://oss-" + creds.Region + ".aliyuncs.com"

	client, err := oss.New(endpoint, creds.Creds.AccessKeyID, creds.Creds.SecretAccessKey, oss.SecurityToken(creds.Creds.SessionToken))
	if err != nil {
		return errors.New("create OSS client failed: " + err.Error())
	}

	bucket, err := client.Bucket(creds.BucketName)
	if err != nil {
		return errors.New("get bucket failed: " + err.Error())
	}

	// 使用分片上传
	// 初始化分片上传
	imur, err := bucket.InitiateMultipartUpload(creds.ObjectPath)
	if err != nil {
		return errors.New("initiate multipart upload failed: " + err.Error())
	}

	// 分片大小 (4MB)
	partSize := int64(4 * 1024 * 1024)
	fileSize := int64(len(data))
	partCount := int((fileSize + partSize - 1) / partSize)

	// 上传分片
	parts := make([]oss.UploadPart, partCount)
	for i := 0; i < partCount; i++ {
		start := i * int(partSize)
		end := start + int(partSize)
		if end > len(data) {
			end = len(data)
		}
		partData := data[start:end]

		// 使用 reader 上传分片
		parts[i], err = bucket.UploadPart(imur, strings.NewReader(string(partData)), int64(len(partData)), i+1)
		if err != nil {
			// 取消上传
			bucket.AbortMultipartUpload(imur)
			return errors.New("upload part failed: " + err.Error())
		}
	}

	// 完成分片上传
	_, err = bucket.CompleteMultipartUpload(imur, parts)
	if err != nil {
		return errors.New("complete multipart upload failed: " + err.Error())
	}

	return nil
}
