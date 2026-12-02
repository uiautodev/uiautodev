package webserver

import "net/http"

const docDeviceIDDescription = "设备 ID，前缀区分平台：a- Android、i- iOS、h- HarmonyOS、d- Demo；集群设备为 <slave>.<platform>-<serial>"

// docOK builds the standard success envelope example.
func docOK(data any) DocResponse {
	example := map[string]any{"code": 0, "message": "ok"}
	if data != nil {
		example["data"] = data
	}
	return DocResponse{Status: http.StatusOK, Description: "成功", Example: example}
}

// docError builds an error envelope example.
func docError(status int, message string) DocResponse {
	return DocResponse{
		Status:      status,
		Description: message,
		Example:     map[string]any{"code": status, "message": message},
	}
}

// docJSONBody documents an application/json request body.
func docJSONBody(description string, fields []DocField, example any) *DocBody {
	return &DocBody{
		ContentType: "application/json",
		Description: description,
		Fields:      fields,
		Example:     example,
	}
}

// docMultipartBody documents a multipart/form-data upload.
func docMultipartBody(description string, fields []DocField) *DocBody {
	return &DocBody{
		ContentType: "multipart/form-data",
		Description: description,
		Fields:      fields,
	}
}

func docPathParam(name, description string) DocParam {
	return DocParam{Name: name, In: DocParamPath, Type: DocTypeString, Required: true, Description: description}
}

func docQueryParam(name string, valueType DocValueType, description string) DocParam {
	return DocParam{Name: name, In: DocParamQuery, Type: valueType, Description: description}
}

func docEnumQueryParam(name, description string, values ...string) DocParam {
	return DocParam{Name: name, In: DocParamQuery, Type: DocTypeString, Description: description, Enum: values}
}

func docHeaderParam(name, description string) DocParam {
	return DocParam{Name: name, In: DocParamHeader, Type: DocTypeString, Required: true, Description: description}
}

func docField(name string, valueType DocValueType, required bool, description string) DocField {
	return DocField{Name: name, Type: valueType, Required: required, Description: description}
}

func docEnumField(name string, valueType DocValueType, required bool, description string, values ...string) DocField {
	return DocField{Name: name, Type: valueType, Required: required, Description: description, Enum: values}
}
