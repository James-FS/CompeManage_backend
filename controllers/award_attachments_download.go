package controllers

import (
	"CompeManage_backend/database"
	"CompeManage_backend/models"
	"CompeManage_backend/utils"
	"archive/zip"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type awardProofDownloadAsset struct {
	AwardID     uint
	ProjectName string
	FileName    string
	FileExt     string
	LocalPath   string
	ModifiedAt  time.Time
}

type awardProofDownloadFailure struct {
	AwardID     uint
	ProjectName string
	FileName    string
	Reason      string
}

// DownloadAwardAttachments streams the proof file for one award, or a ZIP for
// a multi-file award / all awards in one competition.
func DownloadAwardAttachments(c *gin.Context) {
	awardID, awardErr := parseOptionalPositiveID(c.Query("award_id"))
	compID, compErr := parseOptionalPositiveID(c.Query("comp_id"))
	if awardErr != nil || compErr != nil || (awardID == 0) == (compID == 0) {
		utils.BadRequest(c, "请指定一个有效的奖项ID或赛事ID")
		return
	}

	db := database.DB.WithContext(c.Request.Context())
	var scope *UserAccessScope
	var competition models.CompDirectory
	var awards []models.Award
	if awardID > 0 {
		var award models.Award
		if err := db.Where("delete_time IS NULL AND status IN ?", []string{"approved", "1"}).First(&award, awardID).Error; err != nil {
			utils.NotFound(c, "获奖记录不存在或尚未通过")
			return
		}
		var ok bool
		var scopedCompetition *models.CompDirectory
		scope, scopedCompetition, ok = requireAwardCompetition(c, award.CompID)
		if !ok {
			return
		}
		competition = *scopedCompetition
		awards = []models.Award{award}
	} else {
		var ok bool
		var scopedCompetition *models.CompDirectory
		scope, scopedCompetition, ok = requireAwardCompetition(c, compID)
		if !ok {
			return
		}
		competition = *scopedCompetition
		if err := db.Where("comp_id = ? AND delete_time IS NULL AND status IN ?", compID, []string{"approved", "1"}).Order("id ASC").Find(&awards).Error; err != nil {
			utils.InternalServerError(c, "查询赛事获奖附件失败", err)
			return
		}
	}

	userIDValue, exists := c.Get("user_id")
	userID, validUserID := userIDValue.(uint)
	if !exists || !validUserID {
		utils.Unauthorized(c, "请先登录")
		return
	}

	var requestedCount int
	assets := make([]awardProofDownloadAsset, 0)
	failures := make([]awardProofDownloadFailure, 0)
	for _, award := range awards {
		projectName := strings.TrimSpace(award.ProjectName)
		if projectName == "" {
			projectName = fmt.Sprintf("奖项%d", award.ID)
		}
		seenURLs := make(map[string]struct{})
		for index, proofURL := range award.ProofAttachments() {
			proofURL = strings.TrimSpace(proofURL)
			if proofURL == "" {
				continue
			}
			if _, duplicate := seenURLs[proofURL]; duplicate {
				continue
			}
			seenURLs[proofURL] = struct{}{}
			requestedCount++
			label := awardProofDisplayName(proofURL, index+1)

			asset, record, err := resolveAwardProofDownloadAsset(db, award, proofURL)
			if err != nil {
				failures = append(failures, awardProofDownloadFailure{AwardID: award.ID, ProjectName: projectName, FileName: label, Reason: "附件地址无效或文件记录不存在"})
				continue
			}
			asset.AwardID = award.ID
			asset.ProjectName = projectName
			if record != nil && !canAccessAwardProof(c.Request.Context(), userID, scope, *record) {
				failures = append(failures, awardProofDownloadFailure{AwardID: award.ID, ProjectName: projectName, FileName: asset.FileName, Reason: "无权访问此附件"})
				continue
			}
			info, err := os.Stat(asset.LocalPath)
			if err != nil || !info.Mode().IsRegular() {
				failures = append(failures, awardProofDownloadFailure{AwardID: award.ID, ProjectName: projectName, FileName: asset.FileName, Reason: "文件已丢失或不可读取"})
				continue
			}
			asset.ModifiedAt = info.ModTime()
			assets = append(assets, asset)
		}
	}

	if requestedCount == 0 {
		utils.BadRequest(c, "该赛事暂无可下载的获奖证明附件")
		return
	}

	if awardID > 0 && requestedCount == 1 {
		if len(assets) != 1 || len(failures) != 0 {
			utils.NotFound(c, "这份获奖证明不存在或已丢失，请联系管理员核实")
			return
		}
		serveAwardProofDownload(c, assets[0])
		return
	}

	competitionName := sanitizeAwardArchiveName(competition.CompName)
	if competitionName == "" {
		competitionName = fmt.Sprintf("赛事%d", competition.ID)
	}
	archiveName := fmt.Sprintf("%s_获奖附件.zip", competitionName)
	if awardID > 0 {
		archiveName = fmt.Sprintf("%d_%s_附件.zip", awards[0].ID, sanitizeAwardArchiveName(assetsProjectName(awards[0])))
	}
	writeAwardProofArchive(c, archiveName, assets, failures)
}

func parseOptionalPositiveID(value string) (uint, error) {
	if value == "" {
		return 0, nil
	}
	parsed, err := strconv.ParseUint(value, 10, 32)
	if err != nil || parsed == 0 {
		return 0, fmt.Errorf("ID无效")
	}
	return uint(parsed), nil
}

func resolveAwardProofDownloadAsset(db *gorm.DB, award models.Award, proofURL string) (awardProofDownloadAsset, *models.FileRecord, error) {
	asset := awardProofDownloadAsset{}
	if validAwardProofURL(proofURL, false) {
		record, err := findAwardProofRecord(db, proofURL)
		if err != nil {
			return asset, nil, err
		}
		localPath, err := awardProofRecordLocalPath(record)
		if err != nil {
			return asset, nil, err
		}
		asset.LocalPath = localPath
		asset.FileName = record.OriginalName
		asset.FileExt = record.FileExt
		return asset, &record, nil
	}

	// Older award rows may contain a local /static URL instead of a controlled
	// file-record URL. Only allow the legacy award-proof storage roots.
	if !validAwardProofURL(proofURL, true) || !strings.HasPrefix(proofURL, "/static/") {
		return asset, nil, fmt.Errorf("证明文件地址无效")
	}
	relativePath := path.Clean(strings.TrimPrefix(proofURL, "/"))
	if !strings.HasPrefix(relativePath, "static/award_proofs/") && !strings.HasPrefix(relativePath, "static/temp/") {
		return asset, nil, fmt.Errorf("证明文件路径无效")
	}
	asset.LocalPath = filepath.FromSlash(relativePath)
	asset.FileName = path.Base(relativePath)
	asset.FileExt = filepath.Ext(asset.FileName)
	return asset, nil, nil
}

func awardProofRecordLocalPath(record models.FileRecord) (string, error) {
	if record.BizType != "award_proof" && record.BizType != "award_cert" && record.BizType != "temp" {
		return "", fmt.Errorf("证明文件类型无效")
	}
	root, ok := uploadDirs[record.BizType]
	if !ok {
		return "", fmt.Errorf("证明文件目录无效")
	}
	root = path.Clean(filepath.ToSlash(root))
	relativePath := path.Clean(strings.TrimPrefix(filepath.ToSlash(record.StoragePath), "/"))
	if relativePath == root || !strings.HasPrefix(relativePath, root+"/") || strings.HasPrefix(relativePath, "../") {
		return "", fmt.Errorf("证明文件路径无效")
	}
	return filepath.FromSlash(relativePath), nil
}

func awardProofDisplayName(proofURL string, index int) string {
	filename := path.Base(strings.SplitN(proofURL, "?", 2)[0])
	if decoded, err := url.PathUnescape(filename); err == nil {
		filename = decoded
	}
	if hash, original, hasName := strings.Cut(filename, "_"); hasName && len(hash) == 32 {
		filename = original
	}
	filename = sanitizeAwardArchiveName(filename)
	if filename == "" {
		return fmt.Sprintf("附件%d", index)
	}
	return filename
}

func sanitizeAwardArchiveName(value string) string {
	var builder strings.Builder
	for _, char := range strings.TrimSpace(value) {
		if char < 32 || strings.ContainsRune(`<>:"/\\|?*`, char) {
			builder.WriteRune('_')
		} else {
			builder.WriteRune(char)
		}
	}
	clean := strings.Trim(builder.String(), " .")
	runes := []rune(clean)
	if len(runes) > 100 {
		clean = string(runes[:100])
	}
	return clean
}

func assetsProjectName(award models.Award) string {
	if projectName := strings.TrimSpace(award.ProjectName); projectName != "" {
		return projectName
	}
	return fmt.Sprintf("奖项%d", award.ID)
}

func serveAwardProofDownload(c *gin.Context, asset awardProofDownloadAsset) {
	data, err := os.ReadFile(asset.LocalPath)
	if err != nil {
		utils.NotFound(c, "获奖证明文件不存在或已丢失")
		return
	}
	c.Header("Content-Disposition", awardAttachmentDisposition(asset.FileName))
	c.Header("Content-Type", mimeTypeForExtension(asset.FileExt))
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("X-Attachment-Included", "1")
	c.Header("X-Attachment-Skipped", "0")
	c.Data(http.StatusOK, mimeTypeForExtension(asset.FileExt), data)
}

func writeAwardProofArchive(c *gin.Context, archiveName string, assets []awardProofDownloadAsset, failures []awardProofDownloadFailure) {
	tempFile, err := os.CreateTemp("", "compemanage-award-attachments-*.zip")
	if err != nil {
		utils.InternalServerError(c, "创建附件压缩包失败", err)
		return
	}
	tempPath := tempFile.Name()
	defer os.Remove(tempPath)

	zipWriter := zip.NewWriter(tempFile)
	usedPaths := make(map[string]struct{}, len(assets))
	included := 0
	for _, asset := range assets {
		data, readErr := os.ReadFile(asset.LocalPath)
		if readErr != nil {
			failures = append(failures, awardProofDownloadFailure{AwardID: asset.AwardID, ProjectName: asset.ProjectName, FileName: asset.FileName, Reason: "读取文件失败"})
			continue
		}
		folder := fmt.Sprintf("%d_%s", asset.AwardID, sanitizeAwardArchiveName(asset.ProjectName))
		filename := sanitizeAwardArchiveName(asset.FileName)
		if filename == "" {
			filename = fmt.Sprintf("附件%d%s", included+1, asset.FileExt)
		}
		entryPath := uniqueAwardArchivePath(path.Join(folder, filename), usedPaths)
		header := &zip.FileHeader{Name: entryPath, Method: zip.Deflate}
		if !asset.ModifiedAt.IsZero() {
			header.SetModTime(asset.ModifiedAt)
		}
		entry, createErr := zipWriter.CreateHeader(header)
		if createErr != nil {
			_ = zipWriter.Close()
			_ = tempFile.Close()
			utils.InternalServerError(c, "写入附件压缩包失败", createErr)
			return
		}
		if _, writeErr := entry.Write(data); writeErr != nil {
			_ = zipWriter.Close()
			_ = tempFile.Close()
			utils.InternalServerError(c, "写入附件压缩包失败", writeErr)
			return
		}
		included++
	}

	if len(failures) > 0 {
		manifest, createErr := zipWriter.Create("附件未下载清单.txt")
		if createErr != nil {
			_ = zipWriter.Close()
			_ = tempFile.Close()
			utils.InternalServerError(c, "写入附件失败清单失败", createErr)
			return
		}
		if _, writeErr := io.WriteString(manifest, formatAwardProofFailureManifest(failures)); writeErr != nil {
			_ = zipWriter.Close()
			_ = tempFile.Close()
			utils.InternalServerError(c, "写入附件失败清单失败", writeErr)
			return
		}
	}
	if err := zipWriter.Close(); err != nil {
		_ = tempFile.Close()
		utils.InternalServerError(c, "完成附件压缩包失败", err)
		return
	}
	info, err := tempFile.Stat()
	if err != nil {
		_ = tempFile.Close()
		utils.InternalServerError(c, "读取附件压缩包失败", err)
		return
	}
	if _, err := tempFile.Seek(0, io.SeekStart); err != nil {
		_ = tempFile.Close()
		utils.InternalServerError(c, "读取附件压缩包失败", err)
		return
	}
	defer tempFile.Close()

	c.Header("Content-Disposition", awardAttachmentDisposition(archiveName))
	c.Header("Content-Type", "application/zip")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("X-Attachment-Included", strconv.Itoa(included))
	c.Header("X-Attachment-Skipped", strconv.Itoa(len(failures)))
	c.DataFromReader(http.StatusOK, info.Size(), "application/zip", tempFile, nil)
}

func uniqueAwardArchivePath(candidate string, used map[string]struct{}) string {
	if _, exists := used[candidate]; !exists {
		used[candidate] = struct{}{}
		return candidate
	}
	extension := path.Ext(candidate)
	base := strings.TrimSuffix(candidate, extension)
	for suffix := 2; ; suffix++ {
		unique := fmt.Sprintf("%s (%d)%s", base, suffix, extension)
		if _, exists := used[unique]; !exists {
			used[unique] = struct{}{}
			return unique
		}
	}
}

func formatAwardProofFailureManifest(failures []awardProofDownloadFailure) string {
	var builder strings.Builder
	builder.WriteString("以下获奖证明未能加入压缩包：\r\n")
	for _, failure := range failures {
		fmt.Fprintf(&builder, "奖项ID：%d\t项目：%s\t附件：%s\t原因：%s\r\n",
			failure.AwardID,
			strings.NewReplacer("\r", " ", "\n", " ", "\t", " ").Replace(failure.ProjectName),
			strings.NewReplacer("\r", " ", "\n", " ", "\t", " ").Replace(failure.FileName),
			strings.NewReplacer("\r", " ", "\n", " ", "\t", " ").Replace(failure.Reason),
		)
	}
	return builder.String()
}

func awardAttachmentDisposition(filename string) string {
	return fmt.Sprintf("attachment; filename*=UTF-8''%s", url.QueryEscape(filename))
}
