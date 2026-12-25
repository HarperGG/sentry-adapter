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
		regexp.MustCompile(`(?i)白屏|闪退|页面崩溃|(?:接口|请求|HTTP)\s*(?:返回|报)?\s*(?:失败|超时|异常|报错|[45][0-9]{2}\b)`),
		"平台或接口",
		"描述中有页面或请求异常，优先排查操作在哪一步中断，暂不能确定是客户端还是服务端的问题。",
		"请提供出错时的操作、时间和完整报错，若有请求失败请附状态码。",
	},
	{
		regexp.MustCompile(`结算失败|结算异常|无法结算|结算不成功`),
		"业务结算",
		"结算失败可能与本次任务适用的规则或待结算数据有关。仅凭失败状态还不能排除平台异常。",
		"先看这次结算的首条失败明细。若提示未匹配规则，核对规则生效时间和适用品类。若提示缺少字段，核对对应的结算数据。",
	},
	{
		regexp.MustCompile(`缺帧|丢帧|(?:点云|原始数据|源文件|标定文件|图片|图像)(?:缺失|损坏|不完整|错位|不同步)`),
		"数据质量",
		"优先核对源数据是否完整、各视角是否对齐。仍需区分原始数据异常和平台展示异常。",
		"选一个异常帧，对比源文件与标注页同一帧、同一视角的内容。",
	},
	{
		regexp.MustCompile(`数据准备(?:状态为|状态是|显示)?失败|预处理失败|数据导入失败`),
		"数据准备",
		"失败发生在数据准备环节，可能涉及输入文件校验或后台处理任务。仅凭状态无法判断源数据是否有问题。",
		"查看准备任务的首条报错，区分文件缺失、格式校验失败和任务执行超时。",
	},
	{
		regexp.MustCompile(`不(?:会|能|再)?流转|无法流转|未流转|流转失败|卡在.{0,12}(?:质检|审核|自动检查|验收)`),
		"任务流转",
		"优先确认当前节点是否已完成，以及下一节点的触发条件是否满足。",
		"查看最近一次节点执行记录。若当前节点已成功，再核对下一节点是否生成了任务。",
	},
	{
		regexp.MustCompile(`(?:权限|规则|配置)(?:已保存但|已配置但|仍)?(?:不生效|未生效|没有生效)`),
		"业务配置",
		"已保存的配置可能还未对当前对象生效，需先确认实际命中的规则。",
		"核对配置的生效时间和适用范围，再对比一个配置已生效的同类任务。",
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
