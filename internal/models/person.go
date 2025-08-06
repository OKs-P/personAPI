package models

import "time"

type Person struct {
	ID          int       `json:"id"`
	FirstName   string    `json:"first_name" validate:"required"`
	LastName    string    `json:"last_name" validate:"required"`
	Age         int       `json:"age"`
	Gender      string    `json:"gender"`
	Nationality string    `json:"nationality"`
	CreatedAt   time.Time `json:"created_at"`
	Emails      []Email   `json:"emails,omitempty"`
}

type PersonRequest struct {
	FirstName string   `json:"first_name" validate:"required,min=2,max=100"`
	LastName  string   `json:"last_name" validate:"required,min=2,max=100"`
	Emails    []string `json:"emails,omitempty" validate:"omitempty,dive,email" example:"user@example.com" swaggertype:"array,string" x-order:"0"`
}

// @Email
type Email struct {
	ID        int       `json:"id"`
	PersonID  int       `json:"person_id"`
	Address   string    `json:"address" validate:"email"`
	CreatedAt time.Time `json:"created_at"`
}
