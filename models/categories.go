package models

import "gorm.io/gorm"

// Categories is the Belajar menu: one fixed row per Belajar hub card,
// identified by Key (kartu_ar, dongeng, angka, huruf), holding the card's
// name, subtitle (Description) and icon image. Rows without a key are legacy and never served.
// Hidden is unused; cards are turned on or off with feature flags.
type Categories struct {
	BaseModel
	Key         *string `gorm:"column:key" json:"key"`
	Name        string  `json:"name"`
	Description string  `gorm:"column:description" json:"description"`
	ImageUrl    string  `json:"image_url"`
	Hidden      bool    `gorm:"column:hidden;default:false" json:"hidden"`
}

func FindAll(db *gorm.DB) ([]Categories, error) {
	var categories []Categories

	result := db.Where("is_deleted = ? AND key IS NOT NULL", false).Order("key").Find(&categories)
	if result.Error != nil {
		return nil, result.Error
	}
	return categories, nil

}
