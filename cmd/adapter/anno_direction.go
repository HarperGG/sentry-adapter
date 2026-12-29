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
		regexp.MustCompile(`(?i)白屏|闪退|(?:页面|前端)(?:崩溃|异常|报错)|(?:图片|图像|资源)加载(?:失败|异常|超时)|保存(?:失败|报错)|无法保存|(?:接口|请求|HTTP)\s*(?:返回|报)?\s*(?:失败|超时|异常|报错|[45][0-9]{2}\b)`),
		"平台或接口",
		"页面或请求异常，需区分客户端和服务端故障。",
		"记录出错时间、操作和报错。若请求失败，查看响应状态码。",
	},
	{
		regexp.MustCompile(`结算失败|结算异常|无法结算|结算不成功`),
		"业务结算",
		"本批次可能未命中规则，或结算明细校验失败。",
		"查看首条失败明细。若未匹配规则，核对生效时间和适用品类。若缺少字段，核对结算数据。",
	},
	{
		regexp.MustCompile(`缺帧|丢帧|(?:点云|原始数据|源文件|标定文件|图片|图像)(?:缺失|损坏|不完整|错位|不同步)`),
		"数据质量",
		"需区分源数据异常和平台展示异常。",
		"选取一个异常帧。对比源文件与标注页同一视角的内容。",
	},
	{
		regexp.MustCompile(`数据准备(?:状态为|状态是|显示)?失败|预处理失败|数据导入失败`),
		"数据准备",
		"可能是输入校验失败，也可能是后台任务执行异常。",
		"查看准备任务的首条报错。区分文件缺失、格式错误和任务超时。",
	},
	{
		regexp.MustCompile(`不(?:会|能|再)?流转|无法流转|未流转|流转失败|卡在.{0,12}(?:质检|审核|自动检查|验收)`),
		"任务流转",
		"可能是当前节点未完成，或下游任务未触发。",
		"确认当前节点是否完成。检查下游任务是否生成。若已生成，查看任务执行记录。",
	},
	{
		regexp.MustCompile(`(?:权限|规则|配置)(?:已保存但|已配置但|仍)?(?:不生效|未生效|没有生效)`),
		"业务配置",
		"当前对象可能未命中已保存的配置。",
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
