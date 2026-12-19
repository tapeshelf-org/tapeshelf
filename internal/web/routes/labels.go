package routes

import "net/url"

// The sheets of labels.

func Labels() string { return "/labels" }

func LabelsPDF() string { return "/labels/pdf" }

func LabelsTestPrint() string { return "/labels/test-print" }

func LabelLayout(kind string) string { return "/labels/layouts/" + url.PathEscape(kind) }
