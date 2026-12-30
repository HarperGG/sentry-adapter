package main

import "regexp"

func descriptionResult(category, analysis, step string) annoResponse {
	score := 30
	return annoResponse{
		Status: "部分完成", Basis: "description", Category: category, Analysis: analysis,
		Confidence: "低", ConfidenceScore: &score, NextStep: step,
	}
}

// Older AgentOS prompts return only "信息不足" when Sentry has no match.
// Use explicit symptoms in the question as a fallback, never the dataset name.
var annoSymptoms = []struct {
	pattern                  *regexp.Regexp
	category, analysis, step string
}{
	{
		regexp.MustCompile(`(?:图片|图像)加载(?:失败|异常|超时)`),
		"平台或接口",
		"页面未能正常显示图片。可能是没有拿到有效的图片地址，也可能是地址已返回，但图片下载或解码失败。需要结合出错帧的请求结果区分。",
		"查看报错帧是否发出了图片请求。若已发出，核对状态码和返回内容。",
	},
	{
		regexp.MustCompile(`保存(?:失败|报错)|无法保存`),
		"平台或接口",
		"保存失败可能发生在提交前的字段校验，也可能发生在提交后的服务端处理。仅凭页面提示，还不能确定保存请求是否发出。",
		"复现报错时查看是否发出保存请求。未发出时核对提示字段的值，已发出时查看返回信息。",
	},
	{
		regexp.MustCompile(`(?i)白屏|闪退|(?:页面|前端)(?:崩溃|异常|报错)|资源加载(?:失败|异常|超时)|(?:接口|请求|HTTP)\s*(?:返回|报)?\s*(?:失败|超时|异常|报错|[45][0-9]{2}\b)`),
		"平台或接口",
		"页面异常可能发生在发起请求之前，也可能出现在处理返回结果时。需要对照报错时间和请求记录，才能判断故障发生在哪一步。",
		"记录出错时间、操作和报错。若请求失败，查看响应状态码。",
	},
	{
		regexp.MustCompile(`结算失败|结算异常|无法结算|结算不成功`),
		"业务结算",
		"结算失败可能是当前批次不符合规则的生效条件，也可能是结算明细缺少必填字段。需要先确认失败发生在规则匹配还是明细校验阶段。",
		"查看首条失败明细。若未匹配规则，核对生效时间和适用品类。若缺少字段，核对结算数据。",
	},
	{
		regexp.MustCompile(`缺帧|丢帧|(?:点云|原始数据|源文件|标定文件|图片|图像)(?:缺失|损坏|不完整|错位|不同步)`),
		"数据质量",
		"同一帧在源文件和标注页的表现可以帮助定位问题。若原始数据也有异常，需追溯数据生成过程。若原始数据正常，优先核对页面加载和展示。",
		"选取一个异常帧。对比源文件与标注页同一视角的内容。",
	},
	{
		regexp.MustCompile(`数据准备(?:状态为|状态是|显示)?失败|预处理失败|数据导入失败`),
		"数据准备",
		"准备任务可能在检查输入文件时被拦截，也可能在读取资源或处理数据时中断。仅凭失败状态还无法判断源文件是否有问题。",
		"查看准备任务的首条报错。区分文件缺失、格式错误和任务超时。",
	},
	{
		regexp.MustCompile(`不(?:会|能|再)?流转|无法流转|未流转|流转失败|卡在.{0,12}(?:质检|审核|自动检查|验收)`),
		"任务流转",
		"流程停在当前节点，可能是节点尚未完成，也可能是后续任务没有生成。若后续任务已生成，还需要区分执行失败和页面状态未更新。",
		"确认当前节点是否完成。检查下游任务是否生成。若已生成，查看任务执行记录。",
	},
	{
		regexp.MustCompile(`(?:权限|规则|配置)(?:已保存但|已配置但|仍)?(?:不生效|未生效|没有生效)`),
		"业务配置",
		"配置已保存后，实际生效还可能受适用范围和生效时间影响。需要核对当前任务是否符合规则，以及同一范围内的其他任务是否正常。",
		"核对配置生效时间和适用范围。对比一个配置已生效的同类任务。",
	},
}

var negatedSymptom = regexp.MustCompile(`(?:没有|并非|不是|未见|未发生|未出现|没有出现|排除|无)\s*$`)

func directionFromQuestion(question string) annoResponse {
	symptoms := datasetLabel.ReplaceAllString(question, "")
	for _, hint := range annoSymptoms {
		for _, match := range hint.pattern.FindAllStringIndex(symptoms, -1) {
			if negatedSymptom.MatchString(symptoms[max(0, match[0]-48):match[0]]) {
				continue
			}
			return descriptionResult(hint.category, hint.analysis, hint.step)
		}
	}
	return insufficientResult("")
}

func insufficientResult(step string) annoResponse {
	if step == "" {
		step = "请补充出错前的操作、页面状态或具体报错。"
	}
	return annoResponse{
		Status: "信息不足", Basis: "insufficient", Category: "无法判定", Confidence: "未知",
		Analysis: "现有线索还不足以判断问题方向。", NextStep: step,
	}
}
