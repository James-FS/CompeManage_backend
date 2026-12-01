package controllers

import (
	"CompeManage_backend/database"
	"CompeManage_backend/models"
	"CompeManage_backend/utils"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const MaxPageSize = 100

type ConfigReq struct {
	CompID           uint       `json:"comp_id" binding:"required"`
	ParticipantType  int8       `json:"participant_type"`
	MinTeamMember    int        `json:"min_team_member"`
	MaxTeamMember    int        `json:"max_team_member"`
	RegStartTime     *time.Time `json:"reg_start_time"`
	RegEndTime       *time.Time `json:"reg_end_time"`
	SubmitStartTime  *time.Time `json:"submit_start_time"`
	SubmitEndTime    *time.Time `json:"submit_end_time"`
	GradeRequirement []int      `json:"grade_requirement"`
	AwardHierarchy   []string   `json:"award_hierarchy"`
	NeedAdvisor      int        `json:"need_advisor"`
	NeedAttachment   int        `json:"need_attachment"`
	NeedRegAudit     *int       `json:"need_reg_audit"`
	Track            []TrackReq `json:"track"`
	// 专家评审配置
	NeedReview       *int       `json:"need_review"`
	ReviewStartTime  *time.Time `json:"review_start_time"`
	ReviewEndTime    *time.Time `json:"review_end_time"`
	ExpertIDs        []uint     `json:"expert_ids"`
	ForceCloseReview bool       `json:"force_close_review"`
}

type TrackReq struct {
	TrackName string        `json:"trackName"`
	SubTrack  []SubTrackReq `json:"subTrack"`
}

type SubTrackReq struct {
	Title string `json:"title"`
}

type ApplicationReq struct {
	RegID             uint            `json:"reg_id"`
	ParticipationType string          `json:"participation_type"`
	CompID            uint            `json:"comp_id" binding:"required"`
	TeamName          string          `json:"team_name"`
	Leader            MemberReq       `json:"leader"`
	Members           []MemberReq     `json:"members"`
	AdvisorID         *uint           `json:"advisor_id"`
	AdvisorInfo       AdvisorInfoList `json:"advisor_info"`
	AttachmentUrl     string          `json:"attachment_url"`
	Track             string          `json:"track"`
}

// AdvisorInfoList accepts both the legacy single-object payload and the current array payload.
type AdvisorInfoList []models.AdvisorInfo

func (advisors *AdvisorInfoList) UnmarshalJSON(data []byte) error {
	data = bytes.TrimSpace(data)
	if len(data) == 0 || bytes.Equal(data, []byte("null")) {
		*advisors = nil
		return nil
	}
	if data[0] == '[' {
		var list []models.AdvisorInfo
		if err := json.Unmarshal(data, &list); err != nil {
			return err
		}
		*advisors = AdvisorInfoList(list)
		return nil
	}

	var advisor models.AdvisorInfo
	if err := json.Unmarshal(data, &advisor); err != nil {
		return err
	}
	*advisors = AdvisorInfoList{advisor}
	return nil
}

type MemberReq struct {
	Name    string `json:"name" binding:"required"`
	StuID   string `json:"stuID" binding:"required"`
	Phone   string `json:"phone"`
	Email   string `json:"email"`
	College string `json:"college"`
}

type AuditListResp struct {
	ID            uint   `json:"id"`
	CompID        uint   `json:"comp_id"`
	CompName      string `json:"comp_name"`
	TeamName      string `json:"team_name"`
	LeaderName    string `json:"leader_name"`
	StuID         string `json:"stu_id"`
	Email         string `json:"email"`
	Phone         string `json:"phone"`
	CreateTime    string `json:"create_time"`
	Status        int8   `json:"status"`
	AttachmentUrl string `json:"attachment_url"`
}

type SubmitWorkReq struct {
	RegID   uint   `json:"reg_id" binding:"required"`
	WorkUrl string `json:"work_attachment_url"`
}

type UserListReq struct {
	Page     int    `form:"page" binding:"required,min=1"`
	PageSize int    `form:"page_size" binding:"required,min=1,max=100"`
	Role     string `form:"role" binding:"required"`
	Search   string `form:"search"`
}

type UserListResp struct {
	ID       uint   `json:"id"`
	Name     string `json:"name"`
	Username string `json:"username"`
	College  string `json:"college"`
	Grade    string `json:"grade"`
	RoleCode string `json:"role_code,omitempty"`
}

type WorkAuditCompListReq struct {
	Page     int    `form:"page"`
	PageSize int    `form:"page_size"`
	CompName string `form:"comp_name"`
	Manager  string `form:"manager"`
	College  string `form:"college"`
	Status   string `form:"status"`
}

type WorkAuditStudentListReq struct {
	CompID   uint   `form:"comp_id" binding:"required"`
	Page     int    `form:"page"`
	PageSize int    `form:"page_size"`
	Keyword  string `form:"keyword"`
}

func isValidTime(t time.Time) bool {
	return !t.IsZero() && t.Year() > 1970
}

func removeUploadedFile(c *gin.Context, fileUrl string) {
	userIDValue, exists := c.Get("user_id")
	userID, valid := userIDValue.(uint)
	if !exists || !valid {
		return
	}
	ctx := c.Request.Context()
	for _, url := range attachmentURLs(fileUrl) {
		const downloadPrefix = "/api/file/download/"
		if !strings.HasPrefix(url, downloadPrefix) {
			continue
		}
		parts := strings.SplitN(strings.TrimPrefix(url, downloadPrefix), "/", 2)
		if len(parts) != 2 {
			continue
		}
		filename := strings.SplitN(parts[1], "_", 2)
		if len(filename) != 2 || len(filename[0]) != 32 {
			continue
		}

		if _, err := deleteUnlinkedFile(ctx, userID, filename[0], parts[0]); err != nil {
			fmt.Println("清理垃圾文件失败:", err)
		}
	}
}

func SaveRegConfig(c *gin.Context) {
	var req ConfigReq
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.BadRequest(c, "参数格式错误")
		return
	}

	if req.RegStartTime == nil || req.RegEndTime == nil {
		utils.BadRequest(c, "报名起止时间不能为空")
		return
	}

	if (req.SubmitStartTime == nil) != (req.SubmitEndTime == nil) {
		utils.BadRequest(c, "作品提交时间必须同时填写开始和结束")
		return
	}

	scope, ok := requireUserAccessScope(c)
	if !ok {
		return
	}

	var comp models.CompDirectory
	db := database.DB.WithContext(c.Request.Context()).Model(&models.CompDirectory{}).Where("id = ?", req.CompID)
	db = applyCompetitionScope(db, scope, "comp_directories")

	if err := db.First(&comp).Error; err != nil {
		utils.Forbidden(c, "您无权操作此赛事或赛事不存在")
		return
	}

	if !requireCompetitionWrite(c, scope, comp, "reg:config:edit") {
		return
	}
	gradeJson, err := json.Marshal(req.GradeRequirement)
	if err != nil {
		utils.InternalServerError(c, "年级数据处理失败", err)
		return
	}

	hierarchyJson, err := json.Marshal(req.AwardHierarchy)
	if err != nil {
		utils.InternalServerError(c, "奖项信息处理失败", err)
		return
	}

	trackJson, err := json.Marshal(req.Track)
	if err != nil {
		utils.InternalServerError(c, "赛道数据处理失败", err)
		return
	}

	var detail models.CompDetail
	err = database.DB.WithContext(c.Request.Context()).Where("comp_id = ?", req.CompID).First(&detail).Error

	detail.CompID = req.CompID
	detail.ParticipantType = req.ParticipantType
	detail.MinTeamMember = req.MinTeamMember
	detail.MaxTeamMember = req.MaxTeamMember
	detail.NeedAdvisor = req.NeedAdvisor
	detail.NeedAttachment = req.NeedAttachment
	needRegAudit := 1
	if detail.ID != 0 && (detail.NeedRegAudit == 0 || detail.NeedRegAudit == 1) {
		needRegAudit = detail.NeedRegAudit
	}
	if req.NeedRegAudit != nil {
		if *req.NeedRegAudit != 0 && *req.NeedRegAudit != 1 {
			utils.BadRequest(c, "need_reg_audit 仅支持 0 或 1")
			return
		}
		needRegAudit = *req.NeedRegAudit
	}
	detail.NeedRegAudit = needRegAudit
	detail.GradeRequirement = string(gradeJson)
	detail.AwardHierarchy = string(hierarchyJson)

	detail.Track = string(trackJson)

	// 专家评审配置
	if req.NeedReview != nil {
		detail.NeedReview = int8(*req.NeedReview)
	}
	if req.ReviewStartTime != nil {
		detail.ReviewStartTime = *req.ReviewStartTime
	} else {
		// 未提供评审时间必须落哨兵值：time.Time 零值会被写成 '0000-00-00'，
		// 被 MySQL 严格模式拒绝（Error 1292），导致未填评审时间的配置保存 500。
		detail.ReviewStartTime = time.Date(1970, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	if req.ReviewEndTime != nil {
		detail.ReviewEndTime = *req.ReviewEndTime
	} else {
		detail.ReviewEndTime = time.Date(1970, 1, 1, 0, 0, 0, 0, time.UTC)
	}

	// 时间字段判空处理 (防止空指针崩溃)

	if req.RegStartTime != nil {
		detail.RegStartTime = *req.RegStartTime
	}
	if req.RegEndTime != nil {
		detail.RegEndTime = *req.RegEndTime
	}

	if req.SubmitStartTime != nil {
		detail.SubmitStartTime = *req.SubmitStartTime
	} else {
		detail.SubmitStartTime = time.Date(1970, 1, 1, 0, 0, 0, 0, time.UTC)
	}

	if req.SubmitEndTime != nil {
		detail.SubmitEndTime = *req.SubmitEndTime
	} else {
		detail.SubmitEndTime = time.Date(1970, 1, 1, 0, 0, 0, 0, time.UTC)
	}

	detail.CompStartTime = *req.RegStartTime

	if req.SubmitEndTime != nil && req.SubmitEndTime.After(*req.RegEndTime) {
		detail.CompEndTime = *req.SubmitEndTime
	} else {
		detail.CompEndTime = *req.RegEndTime
	}

	if err == gorm.ErrRecordNotFound {
		if err := database.DB.WithContext(c.Request.Context()).Create(&detail).Error; err != nil {
			utils.InternalServerError(c, "创建配置失败", err)
			return
		}
	} else {
		if err := database.DB.WithContext(c.Request.Context()).Save(&detail).Error; err != nil {
			utils.InternalServerError(c, "更新配置失败", err)
			return
		}
	}

	invalidate := sync.OnceFunc(func() { clearCompListCache(c.Request.Context()) })
	defer invalidate()

	// 首次创建时 NeedRegAudit=0 可能被数据库默认值(default:1)覆盖，强制回写以保证配置立即生效。
	if err := database.DB.WithContext(c.Request.Context()).Model(&models.CompDetail{}).
		Where("comp_id = ?", req.CompID).
		Update("need_reg_audit", needRegAudit).Error; err != nil {
		utils.InternalServerError(c, "更新审核开关失败", err)
		return
	}
	detail.NeedRegAudit = needRegAudit

	if detail.NeedRegAudit == 0 {
		if err := database.DB.WithContext(c.Request.Context()).Model(&models.Register{}).
			Where("comp_id = ? AND status IN ?", req.CompID, []int{0, 3}).
			Update("status", gorm.Expr("CASE WHEN status = 3 THEN 4 ELSE 1 END")).Error; err != nil {
			utils.InternalServerError(c, "更新报名审核状态失败", err)
			return
		}
	}

	// 同步评审专家
	if detail.NeedReview == 1 || req.ForceCloseReview {
		now := time.Now()
		warnings := syncReviewTasks(c, req.CompID, req.ExpertIDs, scope.UserID, now, req.ForceCloseReview, "")
		if len(warnings) > 0 {
			invalidateDashboard(c.Request.Context())
			utils.SuccessWithMessage(c, "报名设置保存成功，但有警告："+strings.Join(warnings, "；"), detail)
			return
		}
	}

	now := time.Now()
	newStatus := 0
	if !detail.RegStartTime.After(now) {
		newStatus = 1
	}
	if detail.CompEndTime.Before(now) {
		newStatus = 2
	}

	if err := database.DB.WithContext(c.Request.Context()).Model(&models.CompDirectory{}).
		Where("id = ?", req.CompID).
		Update("status", newStatus).Error; err != nil {
		utils.InternalServerError(c, "更新赛事状态失败", err)
		return
	}

	clearReviewCompListCache(c.Request.Context())

	invalidate()
	utils.SuccessWithMessage(c, "报名设置保存成功", detail)
}

func GetRegConfig(c *gin.Context) {
	compID := c.Query("comp_id")
	if compID == "" {
		utils.BadRequest(c, "缺少 comp_id 参数")
		return
	}

	id, err := strconv.ParseUint(compID, 10, 32)
	if err != nil {
		utils.BadRequest(c, "comp_id 参数格式错误，必须是正整数")
		return
	}

	var comp models.CompDirectory

	if err := database.DB.WithContext(c.Request.Context()).Preload("Detail").First(&comp, id).Error; err != nil {
		utils.NotFound(c, "赛事不存在")
		return
	}
	if c.GetString("role_code") == "college_admin" && !requireCompetitionAccessIfScoped(c, comp.ID) {
		return
	}

	caps, ok := competitionCapabilities(c, comp)
	if !ok {
		return
	}
	if comp.Detail.ID == 0 {
		utils.Success(c, gin.H{"comp_name": comp.CompName, "capabilities": caps})
		return
	}

	detail := comp.Detail

	var grades []int
	if detail.GradeRequirement != "" {
		_ = json.Unmarshal([]byte(detail.GradeRequirement), &grades)
	} else {
		grades = []int{}
	}

	var awardHierarchy []string
	if detail.AwardHierarchy != "" {
		_ = json.Unmarshal([]byte(detail.AwardHierarchy), &awardHierarchy)
	} else {
		awardHierarchy = []string{}
	}

	var track []TrackReq
	if detail.Track != "" {
		if err := json.Unmarshal([]byte(detail.Track), &track); err != nil {
			track = []TrackReq{}
		}
	} else {
		track = []TrackReq{}
	}

	var regStartTime, regEndTime, submitStartTime, submitEndTime *time.Time
	if !detail.RegStartTime.IsZero() {
		regStartTime = &detail.RegStartTime
	}
	if !detail.RegEndTime.IsZero() {
		regEndTime = &detail.RegEndTime
	}

	if isValidTime(detail.SubmitStartTime) {
		submitStartTime = &detail.SubmitStartTime
	}
	if isValidTime(detail.SubmitEndTime) {
		submitEndTime = &detail.SubmitEndTime
	}

	var revStartPtr, revEndPtr *time.Time
	if isValidTime(detail.ReviewStartTime) {
		revStartPtr = &detail.ReviewStartTime
	}
	if isValidTime(detail.ReviewEndTime) {
		revEndPtr = &detail.ReviewEndTime
	}

	// 查询已分配评审专家
	type ExpertItem struct {
		ID       uint   `json:"id"`
		Name     string `json:"name"`
		Username string `json:"username"`
	}
	var experts []ExpertItem
	if detail.NeedReview == 1 {
		var tasks []models.ReviewTask
		database.DB.WithContext(c.Request.Context()).Where("comp_id = ?", detail.CompID).Find(&tasks)
		for _, t := range tasks {
			var user models.User
			if err := database.DB.WithContext(c.Request.Context()).Select("id, realname, username").First(&user, t.ExpertID).Error; err == nil {
				experts = append(experts, ExpertItem{ID: user.ID, Name: user.Realname, Username: user.Username})
			}
		}
	}

	utils.Success(c, gin.H{
		"comp_name":         comp.CompName,
		"capabilities":      caps,
		"participant_type":  detail.ParticipantType,
		"min_team_member":   detail.MinTeamMember,
		"max_team_member":   detail.MaxTeamMember,
		"grade_requirement": grades,
		"need_advisor":      detail.NeedAdvisor,
		"need_attachment":   detail.NeedAttachment,
		"need_reg_audit":    detail.NeedRegAudit,
		"reg_start_time":    regStartTime,
		"reg_end_time":      regEndTime,
		"submit_start_time": submitStartTime,
		"submit_end_time":   submitEndTime,
		"award_hierarchy":   awardHierarchy,
		"track":             track,
		// 专家评审配置
		"need_review":       detail.NeedReview,
		"review_start_time": revStartPtr,
		"review_end_time":   revEndPtr,
		"experts":           experts,
	})
}

func SubmitRegistration(c *gin.Context) {
	var req ApplicationReq
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.BadRequest(c, "参数格式错误")
		return
	}
	if attachmentURLCount(req.AttachmentUrl) > maxBusinessAttachments {
		utils.BadRequest(c, "报名附件最多5个")
		return
	}
	req.AttachmentUrl = attachmentURLsToLegacyString(req.AttachmentUrl)

	_, exists := c.Get("user_id")
	if !exists {
		utils.Unauthorized(c, "未登录")
		return
	}

	var comp models.CompDirectory

	if err := database.DB.WithContext(c.Request.Context()).Preload("Detail").First(&comp, req.CompID).Error; err != nil {
		utils.NotFound(c, "赛事不存在")
		return
	}

	if comp.Detail.ID == 0 {
		removeUploadedFile(c, req.AttachmentUrl)
		utils.BadRequest(c, "赛事配置未完成，暂不接受报名")
		return
	}

	if req.ParticipationType != "" {
		actorID, ok := c.Get("user_id")
		userID, valid := actorID.(uint)
		if !ok || !valid {
			utils.Unauthorized(c, "用户信息异常")
			return
		}
		if err := validateRegistrationParticipation(database.DB.WithContext(c.Request.Context()), &req, comp.Detail, userID); err != nil {
			utils.BadRequest(c, err.Error())
			return
		}
	}

	now := time.Now()

	if now.Before(comp.Detail.RegStartTime) {
		utils.ErrorWithType(c, http.StatusForbidden, "registration_not_open", "报名尚未开始")
		return
	}

	if now.After(comp.Detail.RegEndTime) {
		utils.ErrorWithType(c, http.StatusForbidden, "registration_closed", "报名已截止")
		return
	}

	var trackConfig []TrackReq
	if comp.Detail.Track != "" {
		if err := json.Unmarshal([]byte(comp.Detail.Track), &trackConfig); err == nil && len(trackConfig) > 0 {
			// 赛事配置了赛道，必须填写
			if req.Track == "" {
				utils.BadRequest(c, "该赛事要求必须选择赛道")
				return
			}

			// 验证选择的赛道是否存在
			trackValid := false
			for _, track := range trackConfig {
				if req.Track == track.TrackName {
					trackValid = true
					break
				}
				// 检查是否是 "trackName / subTrackTitle" 格式
				for _, subTrack := range track.SubTrack {
					expectedFormat := track.TrackName + " / " + subTrack.Title
					if req.Track == expectedFormat {
						trackValid = true
						break
					}
				}
				if trackValid {
					break
				}
			}

			if !trackValid {
				utils.BadRequest(c, "选择的赛道无效")
				return
			}
		}
	}

	if comp.Detail.NeedAttachment == 2 && req.AttachmentUrl == "" {
		utils.BadRequest(c, "该赛事要求必须上传报名附件/项目文档")
		return
	}

	// 2026-11-30 修改：指导老师可为空（同学找不到指导老师可自己参赛）。
	// 旧规则 NeedAdvisor==2 强制必填，现改为可选。
	// if comp.Detail.NeedAdvisor == 2 && len(req.AdvisorInfo) == 0 {
	// 	utils.BadRequest(c, "该赛事要求必须填写指导老师")
	// 	return
	// }

	var leader models.User
	if err := database.DB.WithContext(c.Request.Context()).Where("username = ?", req.Leader.StuID).First(&leader).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			utils.BadRequest(c, "负责人学号不存在")
			return
		}
		utils.InternalServerError(c, "查询负责人信息失败", err)
		return
	}

	if !validateRegistrationMembers(c, &req) {
		return
	}

	register := models.Register{
		CompID:        req.CompID,
		LeaderID:      leader.ID,
		TeamName:      req.TeamName,
		AdvisorInfo:   "[]",
		AttachmentUrl: req.AttachmentUrl,
		Status:        0,
		Members:       make([]models.RegMember, 0),
		Track:         req.Track,
	}
	if comp.Detail.NeedRegAudit == 0 {
		register.Status = 1
	}

	if len(req.AdvisorInfo) > 0 {
		advisorJSON, err := json.Marshal(req.AdvisorInfo)
		if err != nil {
			utils.InternalServerError(c, "指导老师信息处理失败", err)
			return
		}
		register.AdvisorInfo = string(advisorJSON)
	}

	leaderMember := models.RegMember{
		Name:      req.Leader.Name,
		StudentID: req.Leader.StuID,
		Phone:     req.Leader.Phone,
		Email:     req.Leader.Email,
		College:   req.Leader.College,
		IsLeader:  true,
	}
	register.Members = append(register.Members, leaderMember)

	for _, m := range req.Members {
		register.Members = append(register.Members, models.RegMember{
			Name:      m.Name,
			StudentID: m.StuID,
			Phone:     m.Phone,
			Email:     m.Email,
			College:   m.College,
			IsLeader:  false,
		})
	}

	if err := database.DB.WithContext(c.Request.Context()).Create(&register).Error; err != nil {
		errStr := strings.ToLower(err.Error())
		if strings.Contains(errStr, "duplicate") || strings.Contains(errStr, "unique") {
			utils.ErrorWithType(c, http.StatusConflict, "registration_exists", "您已报名过该赛事，请勿重复提交")
			return
		}
		utils.InternalServerError(c, "报名失败", err)
		return
	}

	invalidateDashboard(c.Request.Context())
	utils.SuccessWithMessage(c, "报名提交成功", nil)
}

func checkUserIsAdmin(ctx context.Context, userID uint) bool {
	var count int64

	err := database.DB.WithContext(ctx).Table("user_roles").
		Joins("JOIN roles ON roles.id = user_roles.role_id").
		Where("user_roles.user_id = ? AND roles.role_code LIKE ?", userID, "%admin%").
		Count(&count).Error

	if err != nil {
		return false
	}

	return count > 0
}

func GetRegList(c *gin.Context) {
	page, err := strconv.Atoi(c.DefaultQuery("page", "1"))
	if err != nil || page < 1 {
		page = 1
	}

	pageSize, err := strconv.Atoi(c.DefaultQuery("size", "10"))
	if err != nil || pageSize < 1 {
		pageSize = 10
	}

	if pageSize > MaxPageSize {
		pageSize = MaxPageSize
	}

	keyword := c.Query("keyword")
	email := c.Query("email")
	phone := c.Query("phone")
	status := c.Query("status")
	compName := c.Query("comp_name")
	pType := c.Query("participant_type")

	scope, ok := requireUserAccessScope(c)
	if !ok {
		return
	}

	query := database.DB.WithContext(c.Request.Context()).Model(&models.Register{}).
		Where("registers.supplement_time IS NULL").
		Joins("LEFT JOIN comp_directories ON comp_directories.id = registers.comp_id").
		Joins("LEFT JOIN comp_details ON comp_details.comp_id = registers.comp_id").
		Preload("Competition").
		Preload("Competition.Detail").
		Preload("Leader").
		Preload("Members")

	query = applyCompetitionScope(query, scope, "comp_directories")

	if compName != "" {
		query = query.Where("comp_directories.comp_name LIKE ?", "%"+compName+"%")
	}

	if status != "" {
		query = query.Where("registers.status = ?", status)
	}

	if pType != "" {
		query = query.Where("comp_details.participant_type = ?", pType)
	}

	needUserJoin := keyword != "" || email != ""
	if needUserJoin {
		query = query.Joins("LEFT JOIN users ON users.id = registers.leader_id")
	}

	if keyword != "" {
		query = query.Where(
			"registers.team_name LIKE ? OR users.realname LIKE ? OR users.username LIKE ?",
			"%"+keyword+"%",
			"%"+keyword+"%",
			"%"+keyword+"%",
		)
	}

	if email != "" {
		query = query.Where(
			"EXISTS (SELECT 1 FROM reg_members WHERE reg_members.reg_id = registers.id AND reg_members.email LIKE ? AND reg_members.is_leader = ?)",
			"%"+email+"%",
			true,
		)
	}

	if phone != "" {
		query = query.Where(
			"EXISTS (SELECT 1 FROM reg_members WHERE reg_members.reg_id = registers.id AND reg_members.phone LIKE ? AND reg_members.is_leader = ?)",
			"%"+phone+"%",
			true,
		)
	}

	var total int64
	if err := query.Count(&total).Error; err != nil {
		utils.InternalServerError(c, "查询失败", err)
		return
	}

	var list []models.Register
	offset := (page - 1) * pageSize

	if err := query.Order("registers.create_time desc").Offset(offset).Limit(pageSize).Find(&list).Error; err != nil {
		utils.InternalServerError(c, "获取数据失败", err)
		return
	}

	type AuditListResp struct {
		ID            uint               `json:"id"`
		CompID        uint               `json:"comp_id"`
		CompName      string             `json:"comp_name"`
		TeamName      string             `json:"team_name"`
		LeaderName    string             `json:"leader_name"`
		StuID         string             `json:"stu_id"`
		Email         string             `json:"email"`
		Phone         string             `json:"phone"`
		CreateTime    string             `json:"create_time"`
		Status        int8               `json:"status"`
		AttachmentUrl string             `json:"attachment_url"`
		Members       []models.RegMember `json:"members"`
		AdvisorInfo   string             `json:"advisor_info"`
	}

	var respList []AuditListResp
	for _, item := range list {
		leaderName := "未知"
		stuID := ""
		leaderEmail := ""
		leaderPhone := ""

		for _, m := range item.Members {
			if m.IsLeader {
				leaderEmail = m.Email
				leaderPhone = m.Phone

				if leaderName == "未知" || leaderName == "" {
					leaderName = m.Name
				}
				break
			}
		}

		respList = append(respList, AuditListResp{
			ID:         item.ID,
			CompID:     item.CompID,
			CompName:   item.Competition.CompName,
			TeamName:   item.TeamName,
			LeaderName: leaderName,
			StuID:      stuID,
			Email:      leaderEmail,
			Phone:      leaderPhone,
			CreateTime: item.CreatedAt.Format("2006-01-02 15:04"),
			Status: func() int8 {
				if item.Status == 0 && item.Competition.Detail.NeedRegAudit == 0 {
					return 1
				}
				if item.Status == 3 && item.Competition.Detail.NeedRegAudit == 0 {
					return 4
				}
				return item.Status
			}(),
			AttachmentUrl: item.AttachmentUrl,
			Members:       item.Members,
			AdvisorInfo:   item.AdvisorInfo,
		})
	}

	utils.Success(c, gin.H{
		"list":  respList,
		"total": total,
	})
}

func GetRegDetail(c *gin.Context) {
	regID := c.Query("id")
	if regID == "" {
		utils.BadRequest(c, "缺少 id 参数")
		return
	}

	regid, err := strconv.Atoi(regID)
	if err != nil {
		utils.BadRequest(c, "id 参数格式错误，必须是正整数")
		return
	}

	var reg models.Register
	err = database.DB.WithContext(c.Request.Context()).
		Preload("Competition").
		Preload("Leader").
		Preload("Members").
		First(&reg, regid).Error

	if err != nil {
		utils.NotFound(c, "报名记录不存在")
		return
	}
	scope, ok := requireUserAccessScope(c)
	if !ok {
		return
	}

	if !canAccessLoadedCompetition(database.DB.WithContext(c.Request.Context()), scope, reg.Competition) {
		utils.Forbidden(c, "无权查看此记录")
		return
	}

	leaderName := "未知"
	stuID := ""
	email := ""
	phone := ""

	if reg.Leader.ID != 0 {
		leaderName = reg.Leader.Realname
		if leaderName == "" {
			leaderName = reg.Leader.Username
		}
		stuID = reg.Leader.Username
	}

	for _, m := range reg.Members {
		if m.IsLeader {
			phone = m.Phone
			email = m.Email

			if reg.Leader.Realname == "" {
				leaderName = m.Name
			}
			break
		}
	}

	utils.Success(c, gin.H{
		"id":             reg.ID,
		"comp_name":      reg.Competition.CompName,
		"team_name":      reg.TeamName,
		"leader_name":    leaderName,
		"stu_id":         stuID,
		"phone":          phone,
		"email":          email,
		"update_time":    reg.UpdatedAt.Format("2006-01-02 15:04:05"),
		"status":         reg.Status,
		"attachment_url": reg.AttachmentUrl,
		"work_url":       reg.WorkAttachmentUrl,
		"members":        reg.Members,
		"advisor_info":   reg.AdvisorInfo,
		"reject_reason":  reg.RejectReason,
		"track":          reg.Track,
	})
}

func GetWorkAuditCompList(c *gin.Context) {
	var req WorkAuditCompListReq
	if err := c.ShouldBindQuery(&req); err != nil {
		utils.BadRequest(c, "参数错误")
		return
	}

	if req.Page < 1 {
		req.Page = 1
	}
	if req.PageSize < 1 {
		req.PageSize = 10
	}
	if req.PageSize > MaxPageSize {
		req.PageSize = MaxPageSize
	}

	scope, ok := requireUserAccessScope(c)
	if !ok {
		return
	}
	now := time.Now()

	db := database.DB.WithContext(c.Request.Context())
	query := db.Model(&models.CompDirectory{}).
		Joins("LEFT JOIN users ON users.id = comp_directories.manager_id AND users.delete_time IS NULL").
		Where(`EXISTS (SELECT 1 FROM comp_details WHERE comp_details.comp_id = comp_directories.id
			AND comp_details.delete_time IS NULL AND comp_details.submit_start_time >= ?
			AND comp_details.submit_start_time <= ?)`, "1971-01-01", now)
	query = applyCompetitionScope(query, scope, "comp_directories")
	if name := strings.TrimSpace(req.CompName); name != "" {
		query = query.Where("comp_directories.comp_name LIKE ?", "%"+name+"%")
	}
	if manager := strings.TrimSpace(req.Manager); manager != "" {
		query = query.Where("users.realname LIKE ?", "%"+manager+"%")
	}
	if college := strings.TrimSpace(req.College); college != "" {
		query = query.Where("users.college = ?", college)
	}
	if status := strings.TrimSpace(req.Status); status != "" {
		query = query.Where("comp_directories.status = ?", status)
	}

	var total int64
	if err := query.Session(&gorm.Session{}).Count(&total).Error; err != nil {
		utils.InternalServerError(c, "查询作品审核赛事总数失败", err)
		return
	}

	type WorkAuditCompResp struct {
		CompID      uint   `json:"comp_id"`
		CompName    string `json:"comp_name"`
		ManagerName string `json:"manager_name"`
		CollegeName string `json:"college_name"`
		SubmitCount int64  `json:"submit_count"`
		Status      int8   `json:"status"`
	}

	list := make([]WorkAuditCompResp, 0, req.PageSize)
	if total > 0 && int64(req.Page-1) <= (total-1)/int64(req.PageSize) {
		if err := query.Select(`
			comp_directories.id AS comp_id,
			comp_directories.comp_name AS comp_name,
			COALESCE(users.realname, '') AS manager_name,
			COALESCE(users.college, '') AS college_name,
			comp_directories.status AS status
		`).
			Order("comp_directories.create_time DESC, comp_directories.id DESC").
			Offset((req.Page - 1) * req.PageSize).Limit(req.PageSize).Scan(&list).Error; err != nil {
			utils.InternalServerError(c, "查询作品审核赛事列表失败", err)
			return
		}
	}
	if len(list) > 0 {
		ids := make([]uint, len(list))
		for i, comp := range list {
			ids[i] = comp.CompID
		}
		var counts []struct {
			CompID      uint
			SubmitCount int64
		}
		if err := db.Model(&models.Register{}).Select("comp_id, COUNT(*) AS submit_count").
			Where("comp_id IN ? AND work_attachment_url <> ''", ids).Group("comp_id").Scan(&counts).Error; err != nil {
			utils.InternalServerError(c, "统计赛事作品提交数量失败", err)
			return
		}
		countByCompetition := make(map[uint]int64, len(counts))
		for _, count := range counts {
			countByCompetition[count.CompID] = count.SubmitCount
		}
		for i := range list {
			list[i].SubmitCount = countByCompetition[list[i].CompID]
		}
	}

	utils.Success(c, gin.H{
		"list":  list,
		"total": total,
		"page":  req.Page,
		"size":  req.PageSize,
	})
}

func GetWorkAuditStudentList(c *gin.Context) {
	var req WorkAuditStudentListReq
	if err := c.ShouldBindQuery(&req); err != nil {
		utils.BadRequest(c, "参数错误")
		return
	}

	if req.Page < 1 {
		req.Page = 1
	}
	if req.PageSize < 1 {
		req.PageSize = 10
	}
	if req.PageSize > MaxPageSize {
		req.PageSize = MaxPageSize
	}

	var comp models.CompDirectory
	if err := database.DB.WithContext(c.Request.Context()).Select("id", "manager_id", "college_id").Where("id = ?", req.CompID).First(&comp).Error; err != nil {
		utils.NotFound(c, "赛事不存在")
		return
	}
	scope, ok := requireUserAccessScope(c)
	if !ok {
		return
	}

	if !canAccessLoadedCompetition(database.DB.WithContext(c.Request.Context()), scope, comp) {
		utils.Forbidden(c, "无权查看该赛事提交信息")
		return
	}

	query := database.DB.WithContext(c.Request.Context()).Table("registers").
		Joins("LEFT JOIN reg_members ON reg_members.reg_id = registers.id AND reg_members.is_leader = ?", true).
		Where("registers.comp_id = ? AND registers.delete_time IS NULL", req.CompID).
		Where("registers.work_attachment_url IS NOT NULL AND registers.work_attachment_url <> ''")

	if strings.TrimSpace(req.Keyword) != "" {
		kw := "%" + strings.TrimSpace(req.Keyword) + "%"
		query = query.Where("registers.team_name LIKE ? OR reg_members.name LIKE ? OR reg_members.username LIKE ?", kw, kw, kw)
	}

	var total int64
	if err := query.Count(&total).Error; err != nil {
		utils.InternalServerError(c, "查询提交学生总数失败", err)
		return
	}

	type WorkAuditStudentResp struct {
		RegID      uint   `json:"reg_id"`
		TeamName   string `json:"team_name"`
		LeaderName string `json:"leader_name"`
		StuID      string `json:"stu_id"`
		College    string `json:"college"`
		Phone      string `json:"phone"`
		Email      string `json:"email"`
		UpdateTime string `json:"update_time"`
	}

	var list []WorkAuditStudentResp
	offset := (req.Page - 1) * req.PageSize
	if err := query.
		Select(`
			registers.id AS reg_id,
			registers.team_name AS team_name,
			COALESCE(reg_members.name, '') AS leader_name,
			COALESCE(reg_members.username, '') AS stu_id,
			COALESCE(reg_members.college, '') AS college,
			COALESCE(reg_members.phone, '') AS phone,
			COALESCE(reg_members.email, '') AS email,
			DATE_FORMAT(registers.update_time, '%Y-%m-%d %H:%i') AS update_time
		`).
		Order("registers.update_time DESC").
		Offset(offset).
		Limit(req.PageSize).
		Scan(&list).Error; err != nil {
		utils.InternalServerError(c, "查询提交学生列表失败", err)
		return
	}

	utils.Success(c, gin.H{
		"list":  list,
		"total": total,
		"page":  req.Page,
		"size":  req.PageSize,
	})
}

func AuditRegister(c *gin.Context) {
	type AuditReq struct {
		ID     uint   `json:"id" binding:"required"`
		Status int8   `json:"status"`
		Reason string `json:"reason"`
	}
	var req AuditReq
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.BadRequest(c, "参数错误")
		return
	}

	if req.Status != 1 && req.Status != 2 {
		utils.BadRequest(c, "非法的审核状态")
		return
	}

	if req.Status == 2 && req.Reason == "" {
		utils.BadRequest(c, "驳回时必须填写原因")
		return
	}

	var reg models.Register
	err := database.DB.WithContext(c.Request.Context()).Preload("Competition").Preload("Competition.Detail").First(&reg, req.ID).Error

	if err != nil {
		utils.NotFound(c, "记录不存在")
		return
	}

	scope, ok := requireUserAccessScope(c)
	if !ok {
		return
	}
	db := database.DB.WithContext(c.Request.Context())
	if !canAccessLoadedCompetition(db, scope, reg.Competition) {
		utils.Forbidden(c, "您无权审核此条记录")
		return
	}
	if reg.SupplementTime != nil {
		utils.BadRequest(c, "获奖补录请在填报审核中处理")
		return
	}
	update := applyCollegeRelatedCompetitionScope(db.Model(&models.Register{}).
		Where("id = ? AND status = ?", reg.ID, 0), db, scope, "registers.comp_id")

	if reg.Competition.Detail.NeedRegAudit == 0 {
		if reg.Status == 0 {
			// 裸模型更新，避免 GORM 将 Preload 的 Competition/Detail 关联一起 Upsert 回写
			if result := update.Updates(map[string]interface{}{"status": 1, "reject_reason": ""}); result.Error == nil && result.RowsAffected > 0 {
				invalidateDashboard(c.Request.Context())
			}
		}
		utils.BadRequest(c, "该赛事已设置为免审核，报名会自动通过")
		return
	}

	if reg.Status != 0 {
		utils.Error(c, 409, 409, "该记录已被审核，请勿重复操作")
		return
	}

	updateMap := map[string]interface{}{
		"status": req.Status,
	}

	if req.Status == 2 {
		updateMap["reject_reason"] = req.Reason
	} else {
		updateMap["reject_reason"] = ""
	}

	// 裸模型更新，避免 GORM 将 Preload 的 Competition/Detail 关联一起 Upsert 回写
	result := update.Updates(updateMap)
	if result.Error != nil {
		utils.InternalServerError(c, "数据库更新失败", result.Error)
		return
	}
	if result.RowsAffected == 0 {
		utils.Conflict(c, "报名状态或项目来源已变化，请刷新后重试")
		return
	}

	invalidateDashboard(c.Request.Context())
	utils.SuccessWithMessage(c, "审核完成", nil)
}

func GetMyRegStatus(c *gin.Context) {
	compid := c.Query("comp_id")
	if compid == "" {
		utils.BadRequest(c, "缺少 comp_id 参数")
		return
	}

	compID, err := strconv.ParseUint(compid, 10, 32)
	if err != nil {
		utils.BadRequest(c, "comp_id 参数格式错误")
		return
	}

	userIDVal, exists := c.Get("user_id")
	if !exists {
		utils.Unauthorized(c, "未登录")
		return
	}

	userID, ok := userIDVal.(uint)
	if !ok {
		utils.InternalServerError(c, "用户信息异常", errors.New("用户ID类型错误"))
		return
	}

	var user models.User
	if err := database.DB.WithContext(c.Request.Context()).Select("username").First(&user, userID).Error; err != nil {
		utils.InternalServerError(c, "获取用户信息失败", err)
		return
	}

	studentID := user.Username

	var reg models.Register
	err = database.DB.WithContext(c.Request.Context()).
		Preload("Members").
		Preload("Competition").
		Preload("Competition.Detail").
		Preload("Leader").
		Joins("INNER JOIN reg_members ON reg_members.reg_id = registers.id").
		Where("registers.comp_id = ? AND reg_members.username = ?", compID, studentID).
		First(&reg).Error

	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			utils.Success(c, nil)
		} else {
			utils.InternalServerError(c, "查询失败", err)
		}
		return
	}

	if reg.Status == 0 && reg.Competition.Detail.NeedRegAudit == 0 {
		reg.Status = 1
		if result := database.DB.WithContext(c.Request.Context()).Model(&models.Register{}).Where("id = ?", reg.ID).Update("status", 1); result.Error == nil && result.RowsAffected > 0 {
			invalidateDashboard(c.Request.Context())
		}
	}

	type MemberResp struct {
		ID       uint   `json:"id"`
		Name     string `json:"name"`
		Username string `json:"username"`
		Phone    string `json:"phone"`
		Email    string `json:"email"`
		College  string `json:"college"`
		IsLeader bool   `json:"is_leader"`
	}

	var membersResp []MemberResp
	for _, m := range reg.Members {
		membersResp = append(membersResp, MemberResp{
			ID:       m.ID,
			Name:     m.Name,
			Username: m.StudentID,
			Phone:    m.Phone,
			Email:    m.Email,
			College:  m.College,
			IsLeader: m.IsLeader,
		})
	}

	utils.Success(c, gin.H{
		"id":             reg.ID,
		"team_name":      reg.TeamName,
		"status":         reg.Status,
		"reject_reason":  reg.RejectReason,
		"attachment_url": reg.AttachmentUrl,
		"members":        membersResp,
		"advisor_info":   reg.AdvisorInfo,
		"advisor_id":     reg.AdvisorID,
		"track":          reg.Track,
	})
}

func ResubmitRegistration(c *gin.Context) {
	var req ApplicationReq
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.BadRequest(c, "参数错误")
		return
	}
	if attachmentURLCount(req.AttachmentUrl) > maxBusinessAttachments {
		utils.BadRequest(c, "报名附件最多5个")
		return
	}
	req.AttachmentUrl = attachmentURLsToLegacyString(req.AttachmentUrl)

	userIDVal, exists := c.Get("user_id")
	if !exists {
		utils.Unauthorized(c, "未登录")
		return
	}

	userID, ok := userIDVal.(uint)
	if !ok {
		utils.InternalServerError(c, "用户信息异常", errors.New("用户ID类型错误"))
		return
	}

	var reg models.Register
	query := database.DB.WithContext(c.Request.Context()).Where("comp_id = ?", req.CompID)
	if req.ParticipationType != "" {
		if req.RegID == 0 {
			utils.BadRequest(c, "缺少原报名记录ID")
			return
		}
		query = query.Where("registers.id = ? AND EXISTS (SELECT 1 FROM reg_members rm JOIN users u ON u.username = rm.username WHERE rm.reg_id = registers.id AND u.id = ? AND u.delete_time IS NULL)", req.RegID, userID)
	} else {
		query = query.Where("leader_id = ?", userID)
	}
	if err := query.First(&reg).Error; err != nil {
		utils.NotFound(c, "未找到原报名记录")
		return
	}

	if reg.Status == 1 {
		utils.ErrorWithType(c, http.StatusForbidden, "registration_already_approved", "审核已通过，无法修改信息")
		return
	}

	var detail models.CompDetail
	if err := database.DB.WithContext(c.Request.Context()).Where("comp_id = ?", req.CompID).First(&detail).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			utils.BadRequest(c, "赛事配置不存在")
		} else {
			utils.InternalServerError(c, "查询赛事配置失败", err)
		}
		return
	}

	var selectedLeader models.User
	if req.ParticipationType != "" {
		if err := validateRegistrationParticipation(database.DB.WithContext(c.Request.Context()), &req, detail, userID); err != nil {
			utils.BadRequest(c, err.Error())
			return
		}
		if err := database.DB.WithContext(c.Request.Context()).Where("username = ?", req.Leader.StuID).First(&selectedLeader).Error; err != nil {
			utils.BadRequest(c, "队长学号不存在")
			return
		}
	}

	now := time.Now()
	if now.Before(detail.RegStartTime) {
		utils.ErrorWithType(c, http.StatusBadRequest, "registration_not_open", "报名尚未开始")
		return
	}

	if now.After(detail.RegEndTime) {
		utils.ErrorWithType(c, http.StatusBadRequest, "registration_closed", "报名已截止，无法重新提交")
		return
	}

	// 验证赛道配置
	var trackConfig []TrackReq
	if detail.Track != "" {
		if err := json.Unmarshal([]byte(detail.Track), &trackConfig); err == nil && len(trackConfig) > 0 {
			// 赛事配置了赛道，必须填写
			if req.Track == "" {
				utils.BadRequest(c, "该赛事要求必须选择赛道")
				return
			}

			// 验证选择的赛道是否存在
			trackValid := false
			for _, track := range trackConfig {
				if req.Track == track.TrackName {
					trackValid = true
					break
				}
				// 检查是否是 "trackName / subTrackTitle" 格式
				for _, subTrack := range track.SubTrack {
					expectedFormat := track.TrackName + " / " + subTrack.Title
					if req.Track == expectedFormat {
						trackValid = true
						break
					}
				}
				if trackValid {
					break
				}
			}

			if !trackValid {
				utils.BadRequest(c, "选择的赛道无效")
				return
			}
		}
	}

	if detail.NeedAttachment == 2 && req.AttachmentUrl == "" {
		utils.BadRequest(c, "该赛事要求必须上传报名附件，请勿删除附件")
		return
	}

	// 2026-11-30 修改：指导老师可为空（同学找不到指导老师可自己参赛）。
	// if detail.NeedAdvisor == 2 && len(req.AdvisorInfo) == 0 {
	// 	utils.BadRequest(c, "该赛事要求必须填写指导老师")
	// 	return
	// }

	if !validateRegistrationMembers(c, &req) {
		return
	}

	tx := database.DB.WithContext(c.Request.Context()).Begin()

	defer func() {
		if r := recover(); r != nil {
			tx.Rollback()
			fmt.Println("事务发生回滚 ", r)
		}
	}()

	if selectedLeader.ID != 0 {
		reg.LeaderID = selectedLeader.ID
	}
	if req.ParticipationType != "" && len(req.AdvisorInfo) == 0 {
		reg.AdvisorInfo = "[]"
	}
	reg.TeamName = req.TeamName
	reg.AttachmentUrl = req.AttachmentUrl
	reg.AdvisorID = req.AdvisorID
	reg.Track = req.Track

	if len(req.AdvisorInfo) > 0 {
		advisorJSON, err := json.Marshal(req.AdvisorInfo)
		if err != nil {
			utils.InternalServerError(c, "指导老师信息处理失败", err)
			return
		}
		reg.AdvisorInfo = string(advisorJSON)
	}

	reg.Status = 0
	if detail.NeedRegAudit == 0 {
		reg.Status = 1
	}
	reg.RejectReason = ""

	if err := tx.Save(&reg).Error; err != nil {
		tx.Rollback()
		utils.InternalServerError(c, "更新失败", err)
		return
	}

	if err := tx.Where("reg_id = ?", reg.ID).Delete(&models.RegMember{}).Error; err != nil {
		tx.Rollback()
		utils.InternalServerError(c, "清理旧成员失败", err)
		return
	}

	var newMembers []models.RegMember
	newMembers = append(newMembers, models.RegMember{
		RegID:     reg.ID,
		Name:      req.Leader.Name,
		StudentID: req.Leader.StuID,
		Phone:     req.Leader.Phone,
		Email:     req.Leader.Email,
		College:   req.Leader.College,
		IsLeader:  true,
	})

	for _, m := range req.Members {
		newMembers = append(newMembers, models.RegMember{
			RegID:     reg.ID,
			Name:      m.Name,
			StudentID: m.StuID,
			Phone:     m.Phone,
			Email:     m.Email,
			College:   m.College,
			IsLeader:  false,
		})
	}

	if err := tx.Create(&newMembers).Error; err != nil {
		tx.Rollback()
		utils.InternalServerError(c, "保存成员失败", err)
		return
	}

	if err := tx.Commit().Error; err != nil {
		fmt.Println("事务提交失败:", err)
		utils.InternalServerError(c, "提交失败，请重试", err)
		return
	}

	invalidateDashboard(c.Request.Context())
	utils.SuccessWithMessage(c, "重新提交成功", nil)
}
func GetMyRegList(c *gin.Context) {
	userIDVal, exists := c.Get("user_id")
	if !exists {
		utils.Unauthorized(c, "未登录")
		return
	}
	userID := userIDVal.(uint)

	var user models.User
	if err := database.DB.WithContext(c.Request.Context()).Select("username").First(&user, userID).Error; err != nil {
		utils.InternalServerError(c, "获取用户信息失败", err)
		return
	}
	studentID := user.Username

	targetRegID := c.Query("id")

	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	pageSize, _ := strconv.Atoi(c.DefaultQuery("size", "10"))
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 10
	}
	if pageSize > MaxPageSize {
		pageSize = MaxPageSize
	}
	offset := (page - 1) * pageSize

	var regs []models.Register
	var total int64

	subQuery := database.DB.WithContext(c.Request.Context()).Model(&models.RegMember{}).
		Select("reg_id").
		Where("username = ?", studentID)

	query := database.DB.WithContext(c.Request.Context()).Model(&models.Register{}).
		Where("id IN (?)", subQuery).
		Preload("Competition").
		Preload("Competition.Detail")

	if c.Query("registration_only") == "true" {
		query = query.Where("registers.supplement_time IS NULL")
	}

	if targetRegID != "" {
		query = query.Where("id = ?", targetRegID)
	}

	query.Count(&total)

	if err := query.Order("create_time desc").Offset(offset).Limit(pageSize).Find(&regs).Error; err != nil {
		utils.InternalServerError(c, "查询失败", err)
		return
	}

	var list []gin.H
	for _, r := range regs {
		compName := "未知赛事"
		submitStartStr := ""
		submitEndStr := ""

		if r.Competition.ID != 0 {
			compName = r.Competition.CompName
			if r.Competition.Detail.ID != 0 {
				if isValidTime(r.Competition.Detail.SubmitStartTime) {
					submitStartStr = r.Competition.Detail.SubmitStartTime.Format("2006-01-02 15:04:05")
				}
				if isValidTime(r.Competition.Detail.SubmitEndTime) {
					submitEndStr = r.Competition.Detail.SubmitEndTime.Format("2006-01-02 15:04:05")
				}
			}
		}

		regAttachment := ""
		if targetRegID != "" {
			regAttachment = r.AttachmentUrl
		}

		list = append(list, gin.H{
			"id":        r.ID,
			"comp_id":   r.CompID,
			"comp_name": compName,
			"status": func() int8 {
				if r.Status == 0 && r.Competition.Detail.NeedRegAudit == 0 {
					return 1
				}
				if r.Status == 3 && r.Competition.Detail.NeedRegAudit == 0 {
					return 4
				}
				return r.Status
			}(),
			"reg_url":           regAttachment,
			"work_url":          r.WorkAttachmentUrl,
			"submit_start_time": submitStartStr,
			"submit_end_time":   submitEndStr,
		})
	}

	utils.Success(c, gin.H{
		"list":  list,
		"total": total,
	})
}

func SubmitWork(c *gin.Context) {
	var req SubmitWorkReq
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.BadRequest(c, "参数错误")
		return
	}
	if attachmentURLCount(req.WorkUrl) > maxWorkAttachments {
		utils.BadRequest(c, "每次最多提交10个作品文件")
		return
	}
	req.WorkUrl = attachmentURLsToLegacyString(req.WorkUrl)

	userIDVal, exists := c.Get("user_id")
	if !exists {
		utils.Unauthorized(c, "未登录")
		return
	}
	userID := userIDVal.(uint)

	var user models.User
	if err := database.DB.WithContext(c.Request.Context()).Select("username").First(&user, userID).Error; err != nil {
		utils.InternalServerError(c, "获取用户信息失败", err)
		return
	}
	currentStuID := user.Username

	var reg models.Register
	if err := database.DB.WithContext(c.Request.Context()).Preload("Competition.Detail").First(&reg, req.RegID).Error; err != nil {
		utils.NotFound(c, "报名记录不存在")
		return
	}

	var count int64
	database.DB.WithContext(c.Request.Context()).Model(&models.RegMember{}).
		Where("reg_id = ? AND username = ?", req.RegID, currentStuID).
		Count(&count)

	if count == 0 {
		utils.Forbidden(c, "无权操作：您不是该团队的成员")
		return
	}

	if reg.Status == 0 && reg.Competition.Detail.NeedRegAudit == 0 {
		reg.Status = 1
		// 裸模型更新，避免 GORM 将 Preload 的 Competition/Detail 关联一起 Upsert 回写
		if result := database.DB.WithContext(c.Request.Context()).Model(&models.Register{}).Where("id = ?", reg.ID).Update("status", 1); result.Error == nil && result.RowsAffected > 0 {
			invalidateDashboard(c.Request.Context())
		}
	}

	if reg.Status != 1 && reg.Status != 4 {
		utils.ErrorWithType(c, http.StatusBadRequest, "work_registration_unapproved", "您的报名未通过审核，无法提交作品")
		return
	}

	now := time.Now()
	detail := reg.Competition.Detail

	if !isValidTime(detail.SubmitStartTime) || !isValidTime(detail.SubmitEndTime) {
		utils.ErrorWithType(c, http.StatusForbidden, "work_not_configured", "该赛事暂未开放作品提交")
		return
	}

	if now.Before(detail.SubmitStartTime) {
		utils.ErrorWithType(c, http.StatusForbidden, "work_not_open", "作品提交通道尚未开启")
		return
	}

	if now.After(detail.SubmitEndTime) {
		utils.ErrorWithType(c, http.StatusForbidden, "work_closed", "作品提交已截止")
		return
	}

	// 裸模型更新，避免 GORM 将 Preload 的 Competition/Detail 关联一起 Upsert 回写
	if err := database.DB.WithContext(c.Request.Context()).Model(&models.Register{}).Where("id = ?", reg.ID).Update("work_attachment_url", req.WorkUrl).Error; err != nil {
		utils.InternalServerError(c, "保存失败", err)
		return
	}

	// 自动创建评审记录，无需管理员手动初始化
	asyncDB := database.DB // 先捕获再进协程，避免后台读全局指针产生数据竞争
	go AutoCreateReviewRecordsForWork(asyncDB, reg.CompID, reg.ID)

	utils.SuccessWithMessage(c, "作品已成功保存", nil)
}

func GetUserList(c *gin.Context) {
	var req UserListReq

	if err := c.ShouldBindQuery(&req); err != nil {
		utils.BadRequest(c, "参数错误")
		return
	}

	if req.PageSize > 50 {
		req.PageSize = 50
	}

	scope, scoped := requestAccessScopeIfAvailable(c)
	if !scoped {
		return
	}
	managedCollege := ""
	if scope != nil && scope.IsCollegeAdmin() {
		var err error
		managedCollege, err = collegeNameForAwardScope(database.DB.WithContext(c.Request.Context()), scope)
		if err != nil {
			utils.InternalServerError(c, "查询管理学院失败", err)
			return
		}
	}

	// 构造缓存 key
	// P6：teacher 一路的语义由「角色」改为「身份」，加版本后缀避免复用语义变更前的旧缓存。
	// 2026-10-31 合并说明：GetUserList 的 Redis 缓存保持移除（2026-10-29 需求：
	// 教师名单不得因缓存冻结而查不到人，此前 college 缓存扩展版本同样存在冻结风险；
	// 列表规模小，直接查库）。保留 develop 新增的院管 college 维度过滤（见下）。
	ctx := c.Request.Context()

	// 2026-10-29：移除本接口 Redis 缓存（曾为差异点根因之一：名单快照可冻结 5 分钟，
	// 角色/身份调整后检索不到人；列表规模小，直接查库）。

	// 2026-10-29：teacher 候选=全校各部门教职工（身份口径），见下；其余（student 等）
	// 保持按角色取人，行为不变。
	var query *gorm.DB
	if req.Role == "teacher" {
		// 需求 2026-10-29：指导老师候选=全校各部门教职工（身份口径 identity_type='staff'），
		// 不再排除带管理/专家角色的教职工——先任教师（仅 teacher 角色或无角色）此前被
		// NOT EXISTS 防御性过滤整体排除，导致按工号检索不到本人。
		query = database.DB.WithContext(ctx).Model(&models.User{}).
			Where("users.delete_time IS NULL").
			Where("users.identity_type = 'staff'")
	} else if req.Role == "award_advisor" {
		query = awardAdvisorCandidates(database.DB.WithContext(ctx).Model(&models.User{}))
	} else {
		query = database.DB.WithContext(ctx).Model(&models.User{}).
			Joins("LEFT JOIN user_roles ON user_roles.user_id = users.id").
			Joins("LEFT JOIN roles ON roles.id = user_roles.role_id").
			Where("roles.role_code = ?", req.Role).
			Where("users.delete_time IS NULL")
	}
	query = query.Select("users.id, users.realname, users.username, users.college, users.grade")
	if managedCollege != "" {
		query = query.Where("users.college = ?", managedCollege)
	}

	if req.Search != "" {
		query = query.Where(
			"users.realname LIKE ? OR users.username LIKE ?",
			"%"+req.Search+"%",
			"%"+req.Search+"%",
		)
	}

	var total int64
	if err := query.Count(&total).Error; err != nil {
		utils.InternalServerError(c, "统计用户数失败", err)
		return
	}

	var users []models.User
	offset := (req.Page - 1) * req.PageSize

	if err := query.
		Order("users.create_time DESC").
		Offset(offset).
		Limit(req.PageSize).
		Find(&users).Error; err != nil {
		utils.InternalServerError(c, "查询用户列表失败", err)
		return
	}

	roleByUser := make(map[uint]string)
	if req.Role == "award_advisor" && len(users) > 0 {
		ids := make([]uint, 0, len(users))
		for _, user := range users {
			ids = append(ids, user.ID)
		}
		var roleRows []struct {
			UserID   uint
			RoleCode string
		}
		if err := database.DB.WithContext(ctx).
			Table("user_roles").
			Select("user_roles.user_id AS user_id, roles.role_code AS role_code").
			Joins("JOIN roles ON roles.id = user_roles.role_id AND roles.delete_time IS NULL").
			Where("user_roles.user_id IN ?", ids).
			Scan(&roleRows).Error; err != nil {
			utils.InternalServerError(c, "查询指导老师角色失败", err)
			return
		}
		for _, row := range roleRows {
			roleByUser[row.UserID] = row.RoleCode
		}
	}

	var respList []UserListResp
	for _, user := range users {
		item := UserListResp{
			ID:       user.ID,
			Name:     user.Realname,
			Username: user.Username,
			College:  user.College,
			Grade:    user.Grade,
		}
		if req.Role == "award_advisor" {
			item.RoleCode = roleByUser[user.ID]
			if item.RoleCode == "" {
				item.RoleCode = "teacher"
			}
		}
		respList = append(respList, item)
	}

	respData := gin.H{
		"list":      respList,
		"total":     total,
		"page":      req.Page,
		"page_size": req.PageSize,
	}

	utils.Success(c, respData)
}

func validateRegistrationMembers(c *gin.Context, req *ApplicationReq) bool {
	if len(req.Members) == 0 {
		return true
	}
	usernames := make([]string, 0, len(req.Members))
	seen := map[string]bool{strings.TrimSpace(req.Leader.StuID): true}
	for i := range req.Members {
		member := &req.Members[i]
		member.StuID = strings.TrimSpace(member.StuID)
		member.Name = strings.TrimSpace(member.Name)
		if member.StuID == "" || member.Name == "" {
			utils.BadRequest(c, "请完整填写参赛成员的姓名和学号")
			return false
		}
		if seen[member.StuID] {
			utils.BadRequest(c, "参赛成员不能重复")
			return false
		}
		seen[member.StuID] = true
		usernames = append(usernames, member.StuID)
	}

	var students []models.User
	if err := database.DB.WithContext(c.Request.Context()).Scopes(studentAccountScope).
		Select("username", "realname", "college").Where("username IN ?", usernames).Find(&students).Error; err != nil {
		utils.InternalServerError(c, "查询参赛成员失败", err)
		return false
	}
	byUsername := make(map[string]models.User, len(students))
	for _, student := range students {
		byUsername[student.Username] = student
	}
	for i := range req.Members {
		member := &req.Members[i]
		student, ok := byUsername[member.StuID]
		if !ok {
			utils.BadRequest(c, fmt.Sprintf("队员学号 %s 不存在或不是学生账号", member.StuID))
			return false
		}
		if member.Name != strings.TrimSpace(student.Realname) {
			utils.BadRequest(c, fmt.Sprintf("队员学号 %s 与系统姓名不匹配", member.StuID))
			return false
		}
		member.Name, member.College = student.Realname, student.College
	}
	return true
}

// Verify the selected mode against the competition's participant limits.
func validateRegistrationParticipation(db *gorm.DB, req *ApplicationReq, detail models.CompDetail, userID uint) error {
	req.TeamName = strings.TrimSpace(req.TeamName)
	if req.TeamName == "" || len([]rune(req.TeamName)) > 255 {
		return errors.New("参赛项目名称不能为空且不能超过255字")
	}
	if req.ParticipationType != "individual" && req.ParticipationType != "team" {
		return errors.New("请选择个人参赛或团队参赛")
	}
	count := len(req.Members) + 1
	min, max := detail.MinTeamMember, detail.MaxTeamMember
	if min < 1 {
		min = 1
	}
	if max < 1 {
		max = 1
	}
	if detail.ParticipantType == 1 {
		if req.ParticipationType != "individual" || count != 1 {
			return errors.New("个人赛只能由本人单独参赛")
		}
	} else if req.ParticipationType == "individual" {
		if min > 1 || count != 1 {
			return errors.New("该赛事不允许个人参赛")
		}
	} else {
		if min < 2 {
			min = 2
		}
		if count < min || count > max {
			return fmt.Errorf("团队参赛人数须为%d-%d人（含队长）", min, max)
		}
	}
	var applicant models.User
	if err := db.First(&applicant, userID).Error; err != nil {
		return errors.New("无法获取申报人信息")
	}
	if req.ParticipationType == "individual" && req.Leader.StuID != applicant.Username {
		return errors.New("个人参赛只能填写本人信息")
	}
	seen := map[string]bool{}
	includesApplicant := false
	all := append([]MemberReq{req.Leader}, req.Members...)
	for _, member := range all {
		if strings.TrimSpace(member.StuID) == "" || strings.TrimSpace(member.Name) == "" {
			return errors.New("请完整填写参赛成员的姓名和学号")
		}
		if seen[member.StuID] {
			return errors.New("参赛成员不能重复")
		}
		seen[member.StuID] = true
		if member.StuID == applicant.Username {
			includesApplicant = true
		}
	}
	if !includesApplicant {
		return errors.New("申报人必须在参赛成员中")
	}
	return nil
}
