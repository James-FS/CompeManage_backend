package controllers

import (
	"CompeManage_backend/models"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"
)

const maxAwardProofFiles = 5

var errTooManyAwardProofs = fmt.Errorf("每次申报最多可提交%d份证明材料", maxAwardProofFiles)

func selectAwardProofs(first string, submitted, existing []string, allowLegacy bool) ([]string, error) {
	if submitted == nil {
		// Older clients edit only the first attachment. Preserve the remaining files.
		first = strings.TrimSpace(first)
		submitted = []string{first}
		for i, url := range existing {
			if i > 0 && url != first {
				submitted = append(submitted, url)
			}
		}
	}
	if len(submitted) == 0 {
		return nil, errInvalidAwardProofURL
	}
	if len(submitted) > maxAwardProofFiles {
		return nil, errTooManyAwardProofs
	}
	urls := make([]string, 0, len(submitted))
	seen := make(map[string]bool, len(submitted))
	for _, url := range submitted {
		url = strings.TrimSpace(url)
		if !validAwardProofURL(url, allowLegacy) {
			return nil, errInvalidAwardProofURL
		}
		if seen[url] {
			return nil, errors.New("证明材料重复，请移除重复文件后提交")
		}
		seen[url] = true
		urls = append(urls, url)
	}
	return urls, nil
}

func updateAwardProofFields(updates map[string]interface{}, previous models.Award, urls []string) {
	updates["proof_url"] = urls[0]
	if len(urls) > 1 {
		data, _ := json.Marshal(urls)
		updates["proof_urls"] = string(data)
	} else if len(previous.ProofURLs) > 0 {
		updates["proof_urls"] = nil
	}
}

func scopeAwardProofURL(q *gorm.DB, url string) *gorm.DB {
	return q.Where("(awards.proof_url = ? OR JSON_CONTAINS(awards.proof_urls, JSON_QUOTE(?)))", url, url)
}
