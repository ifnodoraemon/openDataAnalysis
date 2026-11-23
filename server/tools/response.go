package tools

import (
	"encoding/json"
	"fmt"
)

func toolJSON(payload map[string]interface{}) string {
	encoded, err := json.Marshal(payload)
	if err != nil {
		toolName, _ := payload["tool"].(string)
		errorCode, _ := payload["error_code"].(string)
		return fmt.Sprintf(`{"ok":false,"tool":%s,"error_code":%s,"message":"tool response marshal failed: %s"}`,
			mustJSONString(toolName), mustJSONString(errorCode), mustJSONString(err.Error()))
	}
	return string(encoded)
}

// mustJSONString returns a JSON-encoded string value, falling back to `""` on error.
func mustJSONString(s string) string {
	b, err := json.Marshal(s)
	if err != nil {
		return `""`
	}
	return string(b)
}

func toolSuccess(toolName string, payload map[string]interface{}) string {
	if payload == nil {
		payload = map[string]interface{}{}
	}
	payload["ok"] = true
	payload["tool"] = toolName
	return toolJSON(payload)
}

func toolFailure(toolName, code, message string, payload map[string]interface{}) string {
	if payload == nil {
		payload = map[string]interface{}{}
	}
	payload["ok"] = false
	payload["tool"] = toolName
	payload["error_code"] = code
	payload["message"] = message
	return toolJSON(payload)
}
