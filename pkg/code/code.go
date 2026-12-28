package code

import (
	"fmt"
	"net/http"
	"strings"
)

// Code is an immutable error code object // Code 是一个不可变的错误码对象
// All With* methods return new instances, original object is not modified
// 所有 With* 方法都返回新实例，不修改原对象
type Code struct {
	code          int         // Status code // 状态码
	status        bool        // Status // 状态
	Lang          lang        // Error message // 错误消息
	msg           string      // Error message // 错误消息
	data          interface{} // Data // 数据
	vault         string
	haveVault     bool     // Whether it contains Vault // 是否含有Vault
	haveData      bool     // Whether it contains Data // 是否含有Data
	details       []string // Error detail information // 错误详细信息
	haveDetails   bool     // Whether it contains details // 是否含有详情
	context       string
	haveContext   bool // Whether it contains Context // 是否含有Context
	path          string
	havePath      bool // Whether it contains Path // 是否含有Path
	pageIndex     int
	havePageIndex bool   // Whether it contains PageIndex // 是否含有PageIndex
	clientOpId    string // Optional client operation ID echoed in error ACKs // 可选客户端操作 ID，在错误 ACK 中原样回显
}

func (e *Code) Path() string {
	return e.path
}

func (e *Code) HavePath() bool {
	return e.havePath
}

// ClientOpID returns the optional client operation identifier echoed on error ACKs.
// ClientOpID 返回错误 ACK 回显的可选客户端操作 ID。
func (e *Code) ClientOpID() string {
	return e.clientOpId
}

// WithClientOpID returns a new Code instance carrying the optional clientOpId for error ACK echo.
// WithClientOpID 返回携带可选 clientOpId 的 Code 实例，用于错误 ACK 回显。
func (e *Code) WithClientOpID(clientOpId string) *Code {
	return &Code{
		code:          e.code,
		status:        e.status,
		Lang:          e.Lang,
		msg:           e.msg,
		data:          e.data,
		haveData:      e.haveData,
		vault:         e.vault,
		haveVault:     e.haveVault,
		details:       e.details,
		haveDetails:   e.haveDetails,
		context:       e.context,
		haveContext:   e.haveContext,
		path:          e.path,
		havePath:      e.havePath,
		pageIndex:     e.pageIndex,
		havePageIndex: e.havePageIndex,
		clientOpId:    clientOpId,
	}
}

// WithPath returns a new Code instance containing specified path
// WithPath 返回一个包含指定路径的新 Code 实例
// Original object will not be modified (immutable design)
// 原对象不会被修改（不可变设计）
func (e *Code) WithPath(path string) *Code {
	return &Code{
		code:          e.code,
		status:        e.status,
		Lang:          e.Lang,
		msg:           e.msg,
		data:          e.data,
		haveData:      e.haveData,
		vault:         e.vault,
		haveVault:     e.haveVault,
		details:       e.details,
		haveDetails:   e.haveDetails,
		context:       e.context,
		haveContext:   e.haveContext,
		path:          path,
		havePath:      true,
		pageIndex:     e.pageIndex,
		havePageIndex: e.havePageIndex,
		clientOpId:    e.clientOpId,
	}
}

var codes = map[int]string{}
var maxcode = 0

func NewError(code int, reset ...bool) *Code {
	if _, ok := codes[code]; ok {
		panic(fmt.Sprintf("错误码 %d 已经存在，请更换一个", code))
	}

	l := getLang(code)
	codes[code] = l.GetMessage()

	if code > maxcode {
		maxcode = code
	}

	if len(reset) > 0 && reset[0] {
		maxcode = 0
	}

	return &Code{code: code, status: false, Lang: l}
}

func incr(code int) int {
	if code > maxcode {
		return code
	} else {
		return maxcode + 1
	}
}

var sussCodes = map[int]string{}

func NewSuss(code int) *Code {
	if _, ok := sussCodes[code]; ok {
		panic(fmt.Sprintf("成功码 %d 已经存在，请更换一个", code))
	}
	l := getLang(code)
	sussCodes[code] = l.GetMessage()
	if code > maxcode {
		maxcode = code
	}

	return &Code{code: code, status: true, Lang: l}
}

func getLang(code int) lang {
	return lang{
		zh_cn: zh_cn_messages[code],
		en:    en_messages[code],
	}
}

func (e *Code) Error() string {
	if len(e.details) > 0 {
		return fmt.Sprintf("%s: %s", e.Msg(), strings.Join(e.details, "; "))
	}
	return e.Msg()
}

func (e *Code) ErrorWithErr(err ...error) string {
	if len(err) > 0 {
		return e.Msg() + ": " + err[0].Error()
	}
	return e.Msg()
}

func (e *Code) Code() int {
	return e.code
}

func (e *Code) Status() bool {
	return e.status
}

func (e *Code) Msg() string {
	return e.Lang.GetMessage()
}

func (e *Code) MsgIn(language string) string {
	return e.Lang.GetMessageIn(language)
}

func (e *Code) Msgf(args []interface{}) string {
	return fmt.Sprintf(e.msg, args...)
}

func (e *Code) Details() []string {
	return e.details
}

func (e *Code) Data() interface{} {
	return e.data
}

func (e *Code) Vault() string {
	return e.vault
}

func (e *Code) Context() string {
	return e.context
}

func (e *Code) HaveDetails() bool {
	return e.haveDetails
}

func (e *Code) HaveData() bool {
	return e.haveData
}

func (e *Code) HaveVault() bool {
	return e.haveVault
}

func (e *Code) HaveContext() bool {
	return e.haveContext
}

func (e *Code) PageIndex() int {
	return e.pageIndex
}

func (e *Code) HavePageIndex() bool {
	return e.havePageIndex
}

// WithData returns a new Code instance containing specified data
// WithData 返回一个包含指定数据的新 Code 实例
// Original object will not be modified (immutable design)
// 原对象不会被修改（不可变设计）
func (e *Code) WithData(data interface{}) *Code {
	return &Code{
		code:          e.code,
		status:        e.status,
		Lang:          e.Lang,
		msg:           e.msg,
		data:          data,
		haveData:      true,
		vault:         e.vault,
		haveVault:     e.haveVault,
		details:       e.details,
		haveDetails:   e.haveDetails,
		context:       e.context,
		haveContext:   e.haveContext,
		path:          e.path,
		havePath:      e.havePath,
		pageIndex:     e.pageIndex,
		havePageIndex: e.havePageIndex,
		clientOpId:    e.clientOpId,
	}
}

// WithVault returns a new Code instance containing specified vault
// WithVault 返回一个包含指定 vault 的新 Code 实例
// Original object will not be modified (immutable design)
// 原对象不会被修改（不可变设计）
func (e *Code) WithVault(vault string) *Code {
	return &Code{
		code:          e.code,
		status:        e.status,
		Lang:          e.Lang,
		msg:           e.msg,
		data:          e.data,
		haveData:      e.haveData,
		vault:         vault,
		haveVault:     true,
		details:       e.details,
		haveDetails:   e.haveDetails,
		context:       e.context,
		haveContext:   e.haveContext,
		path:          e.path,
		havePath:      e.havePath,
		pageIndex:     e.pageIndex,
		havePageIndex: e.havePageIndex,
		clientOpId:    e.clientOpId,
	}
}

// WithDetails returns a new Code instance containing specified details
// WithDetails 返回一个包含指定详情的新 Code 实例
// Original object will not be modified (immutable design)
// 原对象不会被修改（不可变设计）
func (e *Code) WithDetails(details ...string) *Code {
	// Create a copy of details to avoid shared underlying array
	// 创建 details 的副本，避免共享底层数组
	newDetails := make([]string, len(details))
	copy(newDetails, details)

	return &Code{
		code:          e.code,
		status:        e.status,
		Lang:          e.Lang,
		msg:           e.msg,
		data:          e.data,
		haveData:      e.haveData,
		vault:         e.vault,
		haveVault:     e.haveVault,
		details:       newDetails,
		haveDetails:   true,
		context:       e.context,
		haveContext:   e.haveContext,
		path:          e.path,
		havePath:      e.havePath,
		pageIndex:     e.pageIndex,
		havePageIndex: e.havePageIndex,
		clientOpId:    e.clientOpId,
	}
}

// WithContext returns a new Code instance containing specified context
// WithContext 返回一个包含指定上下文的新 Code 实例
// Original object will not be modified (immutable design)
// 原对象不会被修改（不可变设计）
func (e *Code) WithContext(context string) *Code {
	return &Code{
		code:          e.code,
		status:        e.status,
		Lang:          e.Lang,
		msg:           e.msg,
		data:          e.data,
		haveData:      e.haveData,
		vault:         e.vault,
		haveVault:     e.haveVault,
		details:       e.details,
		haveDetails:   e.haveDetails,
		context:       context,
		haveContext:   true,
		path:          e.path,
		havePath:      e.havePath,
		pageIndex:     e.pageIndex,
		havePageIndex: e.havePageIndex,
		clientOpId:    e.clientOpId,
	}
}

// WithPageIndex returns a new Code instance containing the specified download page index.
// Used to tag a WSResponse envelope with the download-window page it belongs to (see sync
// pipeline design §2.4/§4); non-paginated responses leave this unset.
// WithPageIndex 返回一个包含指定下载页码的新 Code 实例。
// 用于给 WSResponse 信封标注其所属的下行窗口页码（见同步流水线设计 §2.4/§4）；非分页响应不设置该值。
// Original object will not be modified (immutable design)
// 原对象不会被修改（不可变设计）
func (e *Code) WithPageIndex(pageIndex int) *Code {
	return &Code{
		code:          e.code,
		status:        e.status,
		Lang:          e.Lang,
		msg:           e.msg,
		data:          e.data,
		haveData:      e.haveData,
		vault:         e.vault,
		haveVault:     e.haveVault,
		details:       e.details,
		haveDetails:   e.haveDetails,
		context:       e.context,
		haveContext:   e.haveContext,
		path:          e.path,
		havePath:      e.havePath,
		pageIndex:     pageIndex,
		havePageIndex: true,
		clientOpId:    e.clientOpId,
	}
}

// StatusCode returns the HTTP status to send with this code.
//
// The service answers with HTTP 200 for every application-level error, and clients read the
// `code` field instead. Conditional-write rejections (452 revision conflict, 453 note in
// recycle bin) are the deliberate exception: they are reported as HTTP 409 so generic HTTP
// clients, proxies and agents that only look at the status line still see the failure. Only
// clients that opt in to conditional writes (by sending `revision`) can receive 452; 453 can
// also reach a legacy client writing to a soft-deleted note.
// StatusCode 返回该错误码对应的 HTTP 状态码。服务默认用 200 承载所有应用级错误，由客户端读取
// code 字段；条件写入被拒绝（452 版本冲突、453 笔记在回收站）是刻意的例外，返回 HTTP 409，
// 使只看状态行的通用 HTTP 客户端/代理/agent 也能识别失败。只有显式提供 revision 的客户端才会
// 收到 452；旧式客户端写入软删除笔记时也可能收到 453。
func (e *Code) StatusCode() int {
	switch e.code {
	case ErrorNoteRevisionConflict.code, ErrorNoteDeleted.code:
		return http.StatusConflict
	}
	return http.StatusOK
}

// Is reports whether target matches the current error code.
// This allows errors.Is and assert.ErrorIs to match WithDetails() / WithData() wrapped instances.
// Is 判断目标错误是否匹配当前错误码。
// 这使得 errors.Is 和 assert.ErrorIs 能够正确匹配被 WithDetails() / WithData() 包装后的实例。
func (e *Code) Is(target error) bool {
	t, ok := target.(*Code)
	if !ok {
		return false
	}
	return e.code == t.code
}
