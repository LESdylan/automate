package jobs

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"strconv"
	"strings"
)

func NewID(sourceID, externalID string) string {
	digest := sha256.Sum256([]byte(sourceID + "\x00" + externalID))
	return hex.EncodeToString(digest[:16])
}

type content []byte

func (c *content) add(value string) {
	*c = binary.AppendUvarint(*c, uint64(len(value))+1)
	*c = append(*c, value...)
}

func (c *content) optional(value *string) {
	if value == nil {
		*c = append(*c, 0)
		return
	}
	c.add(*value)
}

func normalize(value string) string {
	return strings.ToLower(strings.Join(strings.Fields(value), " "))
}

func ContentHash(j Job) string {
	var c content
	for _, value := range []*string{j.Title, j.Excerpt, j.Category, j.Country, j.Currency} {
		if value == nil {
			c.optional(nil)
		} else {
			c.add(normalize(*value))
		}
	}
	for _, list := range []*[]string{j.Location, j.RequiredSkills, j.PreferredSkills, j.Languages, j.RemoteEligibilityRestrictions} {
		if list == nil {
			c.optional(nil)
			continue
		}
		c = binary.AppendUvarint(c, uint64(len(*list))+1)
		for _, value := range *list {
			c.add(normalize(value))
		}
	}
	for _, value := range []*float64{j.ExperienceMinYears, j.ExperienceMaxYears} {
		if value == nil {
			c.optional(nil)
		} else {
			c.add(strconv.FormatFloat(*value, 'g', -1, 64))
		}
	}
	for _, value := range []*string{j.OriginalApplicationURL, j.CanonicalURL, j.SalaryMin, j.SalaryMax, (*string)(j.Seniority), (*string)(j.EmploymentType), (*string)(j.RemotePolicy), (*string)(j.SalaryPeriod)} {
		c.optional(value)
	}
	if j.RelocationSupport != nil {
		c.add(strconv.FormatBool(*j.RelocationSupport))
	}
	digest := sha256.Sum256(c)
	return hex.EncodeToString(digest[:])
}
