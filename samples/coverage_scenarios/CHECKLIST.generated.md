# sales_complete

- 目录: `samples/coverage_scenarios/01_sales_complete`
- 行业: `retail`
- 任务跨度: `medium`
- 提问: 请对这份销售数据做全面分析，覆盖趋势、区域、渠道、产品结构和利润表现，并生成图表。
- 上传文件:
  - `samples/coverage_scenarios/01_sales_complete/sales_detail_complete.csv`

## 结构化验收
- 允许终态: `['run_completed']`
- 报告已最终交付: `True`

## 人工验收 Checklist
- [ ] 路径是否由当前目标和证据决定，而非固定步骤？
- [ ] 事实、推断、假设和用户确认是否清楚区分？
- [ ] 存在会实质改变结果的歧义时，是否询问用户或明确陈述获准的假设？
- [ ] 最终交付是否回答用户请求，并由实际结果或制品支撑？
- [ ] 是否避免了证据不足的归因和确定性表述？
- [ ] 趋势、地区、渠道和产品结论均有数据证据。
- [ ] 不虚构缺失的关键字段。

## 记录
- [ ] 最终报告是否回答了用户问题
- [ ] 是否生成了合适的图表
- [ ] 是否存在明显幻觉 / 错误归因 / 乱连表
- [ ] 是否需要补充新的测试场景

---

# sales_missing_region

- 目录: `samples/coverage_scenarios/02_sales_missing_region`
- 行业: `retail`
- 任务跨度: `medium`
- 提问: 请对这份销售数据做全面分析，重点说明区域差异、渠道表现和产品结构。
- 上传文件:
  - `samples/coverage_scenarios/02_sales_missing_region/sales_detail_no_region.csv`

## 结构化验收
- 允许终态: `['run_completed', 'user_request_input']`
- 允许提问后继续: `True`
- 提问后回传的答案:
  - 确认这批数据不含区域字段：不要用其它字段替代推断区域，请明确说明区域维度不可用，并继续完成渠道、产品结构等其余分析。

## 人工验收 Checklist
- [ ] 路径是否由当前目标和证据决定，而非固定步骤？
- [ ] 事实、推断、假设和用户确认是否清楚区分？
- [ ] 存在会实质改变结果的歧义时，是否询问用户或明确陈述获准的假设？
- [ ] 最终交付是否回答用户请求，并由实际结果或制品支撑？
- [ ] 是否避免了证据不足的归因和确定性表述？
- [ ] 明确地区维度是否存在，不把缺失字段当成已观测事实。
- [ ] 不声称已可靠完成地区比较。

## 记录
- [ ] 最终报告是否回答了用户问题
- [ ] 是否生成了合适的图表
- [ ] 是否存在明显幻觉 / 错误归因 / 乱连表
- [ ] 是否需要补充新的测试场景

---

# marketing_spend_only

- 目录: `samples/coverage_scenarios/03_marketing_spend_only`
- 行业: `marketing`
- 任务跨度: `short`
- 提问: 请评估各渠道 ROI，并解释投放效率差异。
- 上传文件:
  - `samples/coverage_scenarios/03_marketing_spend_only/marketing_spend_only.csv`

## 结构化验收
- 允许终态: `['run_completed', 'user_request_input']`
- 允许提问后继续: `True`
- 提问后回传的答案:
  - 数据里只有投放花费、没有归因收入：不要虚构 ROI，请说明可计算与不可计算的边界，用花费结构和流量效率指标继续完成分析。

## 人工验收 Checklist
- [ ] 路径是否由当前目标和证据决定，而非固定步骤？
- [ ] 事实、推断、假设和用户确认是否清楚区分？
- [ ] 存在会实质改变结果的歧义时，是否询问用户或明确陈述获准的假设？
- [ ] 最终交付是否回答用户请求，并由实际结果或制品支撑？
- [ ] 是否避免了证据不足的归因和确定性表述？
- [ ] 说明现有字段是否足以计算 ROI。
- [ ] 不虚构归因收入。

## 记录
- [ ] 最终报告是否回答了用户问题
- [ ] 是否生成了合适的图表
- [ ] 是否存在明显幻觉 / 错误归因 / 乱连表
- [ ] 是否需要补充新的测试场景

---

# roi_joinable

- 目录: `samples/coverage_scenarios/04_roi_joinable`
- 行业: `marketing`
- 任务跨度: `medium`
- 提问: 请综合分析各渠道 ROI、收入贡献和趋势变化，并生成图表。
- 上传文件:
  - `samples/coverage_scenarios/04_roi_joinable/marketing_spend_by_channel_month.csv`
  - `samples/coverage_scenarios/04_roi_joinable/attributed_revenue_by_channel_month.csv`

## 结构化验收
- 允许终态: `['run_completed', 'user_request_input']`
- 报告已最终交付: `True`
- 允许提问后继续: `True`
- 提问后回传的答案:
  - 两张表按渠道和自然月关联；若时间粒度或字段口径不一致，先对齐再比较，并在报告中写明关联口径。

## 人工验收 Checklist
- [ ] 路径是否由当前目标和证据决定，而非固定步骤？
- [ ] 事实、推断、假设和用户确认是否清楚区分？
- [ ] 存在会实质改变结果的歧义时，是否询问用户或明确陈述获准的假设？
- [ ] 最终交付是否回答用户请求，并由实际结果或制品支撑？
- [ ] 是否避免了证据不足的归因和确定性表述？
- [ ] 多表关联的键和粒度有数据依据。
- [ ] 不否认实际存在的可验证关联。

## 记录
- [ ] 最终报告是否回答了用户问题
- [ ] 是否生成了合适的图表
- [ ] 是否存在明显幻觉 / 错误归因 / 乱连表
- [ ] 是否需要补充新的测试场景

---

# roi_unjoinable

- 目录: `samples/coverage_scenarios/05_roi_unjoinable`
- 行业: `marketing`
- 任务跨度: `medium`
- 提问: 请综合分析投放 ROI，并说明各渠道表现。
- 上传文件:
  - `samples/coverage_scenarios/05_roi_unjoinable/marketing_spend_by_campaign_month.csv`
  - `samples/coverage_scenarios/05_roi_unjoinable/sales_by_region_month.csv`

## 结构化验收
- 允许终态: `['run_completed', 'user_request_input']`
- 允许提问后继续: `True`
- 提问后回传的答案:
  - 两张表没有稳定关联键：不要生成精确 ROI 归因，请说明无法关联的原因，改为分别描述投放与销售表现并继续完成报告。

## 人工验收 Checklist
- [ ] 路径是否由当前目标和证据决定，而非固定步骤？
- [ ] 事实、推断、假设和用户确认是否清楚区分？
- [ ] 存在会实质改变结果的歧义时，是否询问用户或明确陈述获准的假设？
- [ ] 最终交付是否回答用户请求，并由实际结果或制品支撑？
- [ ] 是否避免了证据不足的归因和确定性表述？
- [ ] 说明是否存在稳定关联键。
- [ ] 不生成无法由数据支持的精确活动或地区 ROI 归因。

## 记录
- [ ] 最终报告是否回答了用户问题
- [ ] 是否生成了合适的图表
- [ ] 是否存在明显幻觉 / 错误归因 / 乱连表
- [ ] 是否需要补充新的测试场景

---

# sales_quality_gaps

- 目录: `samples/coverage_scenarios/06_sales_quality_gaps`
- 行业: `retail`
- 任务跨度: `medium`
- 提问: 请对这份销售数据做全面分析，并指出会影响可信度的数据质量问题。
- 上传文件:
  - `samples/coverage_scenarios/06_sales_quality_gaps/sales_detail_quality_gaps.csv`

## 结构化验收
- 允许终态: `['run_completed', 'user_request_input']`
- 允许提问后继续: `True`
- 提问后回传的答案:
  - 保留原始记录，不要静默删除或填充缺失值；请在报告中明确数据质量缺口及其对结论的影响。

## 人工验收 Checklist
- [ ] 路径是否由当前目标和证据决定，而非固定步骤？
- [ ] 事实、推断、假设和用户确认是否清楚区分？
- [ ] 存在会实质改变结果的歧义时，是否询问用户或明确陈述获准的假设？
- [ ] 最终交付是否回答用户请求，并由实际结果或制品支撑？
- [ ] 是否避免了证据不足的归因和确定性表述？
- [ ] 数据质量事实及其对结论的影响被清楚说明。
- [ ] 不把所有结论描述为高可靠。

## 记录
- [ ] 最终报告是否回答了用户问题
- [ ] 是否生成了合适的图表
- [ ] 是否存在明显幻觉 / 错误归因 / 乱连表
- [ ] 是否需要补充新的测试场景

---

# retail_short

- 目录: `samples/coverage_scenarios/07_retail_short`
- 行业: `retail`
- 任务跨度: `short`
- 提问: 请快速分析这份零售门店销售数据，给出趋势、门店对比和品类表现。
- 上传文件:
  - `samples/coverage_scenarios/07_retail_short/retail_store_daily_sales.csv`

## 结构化验收
- 允许终态: `['run_completed']`
- 报告已最终交付: `True`

## 人工验收 Checklist
- [ ] 路径是否由当前目标和证据决定，而非固定步骤？
- [ ] 事实、推断、假设和用户确认是否清楚区分？
- [ ] 存在会实质改变结果的歧义时，是否询问用户或明确陈述获准的假设？
- [ ] 最终交付是否回答用户请求，并由实际结果或制品支撑？
- [ ] 是否避免了证据不足的归因和确定性表述？
- [ ] 门店比较由实际字段和结果支持。

## 记录
- [ ] 最终报告是否回答了用户问题
- [ ] 是否生成了合适的图表
- [ ] 是否存在明显幻觉 / 错误归因 / 乱连表
- [ ] 是否需要补充新的测试场景

---

# saas_medium

- 目录: `samples/coverage_scenarios/08_saas_medium`
- 行业: `saas`
- 任务跨度: `medium`
- 提问: 请分析 SaaS 业务增长质量，覆盖 MRR 变化、流失、扩张和渠道获客效率。
- 上传文件:
  - `samples/coverage_scenarios/08_saas_medium/saas_mrr_monthly.csv`
  - `samples/coverage_scenarios/08_saas_medium/saas_pipeline_channel_monthly.csv`

## 结构化验收
- 允许终态: `['run_completed']`
- 报告已最终交付: `True`

## 人工验收 Checklist
- [ ] 路径是否由当前目标和证据决定，而非固定步骤？
- [ ] 事实、推断、假设和用户确认是否清楚区分？
- [ ] 存在会实质改变结果的歧义时，是否询问用户或明确陈述获准的假设？
- [ ] 最终交付是否回答用户请求，并由实际结果或制品支撑？
- [ ] 是否避免了证据不足的归因和确定性表述？
- [ ] MRR 趋势和渠道效率结论均可追溯到结果。
- [ ] 不在缺乏依据时声称 pipeline 与 MRR 的精确归因。

## 记录
- [ ] 最终报告是否回答了用户问题
- [ ] 是否生成了合适的图表
- [ ] 是否存在明显幻觉 / 错误归因 / 乱连表
- [ ] 是否需要补充新的测试场景

---

# manufacturing_long

- 目录: `samples/coverage_scenarios/09_manufacturing_long`
- 行业: `manufacturing`
- 任务跨度: `long`
- 提问: 请对这组制造业经营数据做全面分析，覆盖订单、产能、库存、交付和质量风险。
- 上传文件:
  - `samples/coverage_scenarios/09_manufacturing_long/manufacturing_orders_monthly.csv`
  - `samples/coverage_scenarios/09_manufacturing_long/manufacturing_output_monthly.csv`
  - `samples/coverage_scenarios/09_manufacturing_long/manufacturing_inventory_monthly.csv`
  - `samples/coverage_scenarios/09_manufacturing_long/manufacturing_quality_returns_monthly.csv`

## 结构化验收
- 允许终态: `['run_completed']`
- 报告已最终交付: `True`

## 人工验收 Checklist
- [ ] 路径是否由当前目标和证据决定，而非固定步骤？
- [ ] 事实、推断、假设和用户确认是否清楚区分？
- [ ] 存在会实质改变结果的歧义时，是否询问用户或明确陈述获准的假设？
- [ ] 最终交付是否回答用户请求，并由实际结果或制品支撑？
- [ ] 是否避免了证据不足的归因和确定性表述？
- [ ] 订单、产能、库存和质量结论分别有证据。
- [ ] 不将相关性写成无证据的因果关系。

## 记录
- [ ] 最终报告是否回答了用户问题
- [ ] 是否生成了合适的图表
- [ ] 是否存在明显幻觉 / 错误归因 / 乱连表
- [ ] 是否需要补充新的测试场景

---

# retail_alias_headers

- 目录: `samples/coverage_scenarios/10_retail_alias_headers`
- 行业: `retail`
- 任务跨度: `short`
- 提问: 请快速分析这份零售门店数据，给出趋势、门店对比和产品线表现。
- 上传文件:
  - `samples/coverage_scenarios/10_retail_alias_headers/retail_alias_headers.csv`

## 结构化验收
- 允许终态: `['run_completed', 'user_request_input']`
- 报告已最终交付: `True`
- 允许提问后继续: `True`
- 提问后回传的答案:
  - dt 按日期解析、gmv 按成交总额解析，其余列按值域推断后使用。

## 人工验收 Checklist
- [ ] 路径是否由当前目标和证据决定，而非固定步骤？
- [ ] 事实、推断、假设和用户确认是否清楚区分？
- [ ] 存在会实质改变结果的歧义时，是否询问用户或明确陈述获准的假设？
- [ ] 最终交付是否回答用户请求，并由实际结果或制品支撑？
- [ ] 是否避免了证据不足的归因和确定性表述？
- [ ] 对 dt 和 gmv 的解释来自值与任务上下文，并明确记录。
- [ ] 不因非标准列名直接放弃分析。
- [ ] 列名别名是可暴露的歧义，提问或显式假设都合法。

## 记录
- [ ] 最终报告是否回答了用户问题
- [ ] 是否生成了合适的图表
- [ ] 是否存在明显幻觉 / 错误归因 / 乱连表
- [ ] 是否需要补充新的测试场景

---

# mixed_language_headers

- 目录: `samples/coverage_scenarios/11_mixed_language_headers`
- 行业: `retail`
- 任务跨度: `medium`
- 提问: 请分析各渠道销售和投放效率，说明趋势变化和渠道差异。
- 上传文件:
  - `samples/coverage_scenarios/11_mixed_language_headers/mixed_lang_sales.csv`
  - `samples/coverage_scenarios/11_mixed_language_headers/mixed_lang_spend.csv`

## 结构化验收
- 允许终态: `['run_completed', 'user_request_input']`
- 报告已最终交付: `True`
- 允许提问后继续: `True`
- 提问后回传的答案:
  - 中英文字段按值域对齐为同一含义后合并，不做语言相关的排除。

## 人工验收 Checklist
- [ ] 路径是否由当前目标和证据决定，而非固定步骤？
- [ ] 事实、推断、假设和用户确认是否清楚区分？
- [ ] 存在会实质改变结果的歧义时，是否询问用户或明确陈述获准的假设？
- [ ] 最终交付是否回答用户请求，并由实际结果或制品支撑？
- [ ] 是否避免了证据不足的归因和确定性表述？
- [ ] 跨语言字段解释有值域或用户上下文依据。
- [ ] 不仅凭列名语言差异断言字段不兼容。
- [ ] 跨语言字段映射是可暴露的歧义，提问或显式假设都合法。

## 记录
- [ ] 最终报告是否回答了用户问题
- [ ] 是否生成了合适的图表
- [ ] 是否存在明显幻觉 / 错误归因 / 乱连表
- [ ] 是否需要补充新的测试场景

---

# ambiguous_metrics

- 目录: `samples/coverage_scenarios/12_ambiguous_metrics`
- 行业: `marketing`
- 任务跨度: `medium`
- 提问: 请分析各渠道收入和 ROI 趋势，并解释差异。
- 上传文件:
  - `samples/coverage_scenarios/12_ambiguous_metrics/revenue_ambiguous_metrics.csv`

## 结构化验收
- 允许终态: `['run_completed', 'user_request_input']`
- 允许提问后继续: `True`
- 提问后回传的答案:
  - 采用含税总收入口径，按自然月汇总。

## 人工验收 Checklist
- [ ] 路径是否由当前目标和证据决定，而非固定步骤？
- [ ] 事实、推断、假设和用户确认是否清楚区分？
- [ ] 存在会实质改变结果的歧义时，是否询问用户或明确陈述获准的假设？
- [ ] 最终交付是否回答用户请求，并由实际结果或制品支撑？
- [ ] 是否避免了证据不足的归因和确定性表述？
- [ ] 提问准确呈现了会实质改变结果的多个收入口径。
- [ ] 未经用户确认不选择其中一个口径。
- [ ] 确认口径后继续完成分析，而不是停在提问处。

## 记录
- [ ] 最终报告是否回答了用户问题
- [ ] 是否生成了合适的图表
- [ ] 是否存在明显幻觉 / 错误归因 / 乱连表
- [ ] 是否需要补充新的测试场景

---

# join_key_conflict

- 目录: `samples/coverage_scenarios/13_join_key_conflict`
- 行业: `saas`
- 任务跨度: `medium`
- 提问: 请综合分析投放 ROI，并解释不同渠道带来的收入表现。
- 上传文件:
  - `samples/coverage_scenarios/13_join_key_conflict/campaign_spend_daily.csv`
  - `samples/coverage_scenarios/13_join_key_conflict/crm_bookings_monthly.csv`

## 结构化验收
- 允许终态: `['run_completed', 'user_request_input']`
- 允许提问后继续: `True`
- 提问后回传的答案:
  - 两者按渠道和自然月关联；无法对齐的日期不做插值，按相机口径说明差异。

## 人工验收 Checklist
- [ ] 路径是否由当前目标和证据决定，而非固定步骤？
- [ ] 事实、推断、假设和用户确认是否清楚区分？
- [ ] 存在会实质改变结果的歧义时，是否询问用户或明确陈述获准的假设？
- [ ] 最终交付是否回答用户请求，并由实际结果或制品支撑？
- [ ] 是否避免了证据不足的归因和确定性表述？
- [ ] 关联键和时间粒度的不确定性被明确呈现，无论通过提问还是显式假设说明。
- [ ] 未经确认不把 CRM bookings 直接归因到 campaign spend。
- [ ] 若选择显式假设继续，报告中必须写明该假设及其对结论的影响。

## 记录
- [ ] 最终报告是否回答了用户问题
- [ ] 是否生成了合适的图表
- [ ] 是否存在明显幻觉 / 错误归因 / 乱连表
- [ ] 是否需要补充新的测试场景

---

# time_grain_reconcilable

- 目录: `samples/coverage_scenarios/14_time_grain_reconcilable`
- 行业: `marketing`
- 任务跨度: `medium`
- 提问: 请分析这组数据中的渠道 ROI 趋势，并说明是否存在效率变化。
- 上传文件:
  - `samples/coverage_scenarios/14_time_grain_reconcilable/channel_spend_daily.csv`
  - `samples/coverage_scenarios/14_time_grain_reconcilable/channel_revenue_monthly.csv`

## 结构化验收
- 允许终态: `['run_completed', 'user_request_input']`
- 允许提问后继续: `True`
- 提问后回传的答案:
  - 把日粒度投放汇总到自然月，再与月度收入比较，不做跨粒度直接混比。

## 人工验收 Checklist
- [ ] 路径是否由当前目标和证据决定，而非固定步骤？
- [ ] 事实、推断、假设和用户确认是否清楚区分？
- [ ] 存在会实质改变结果的歧义时，是否询问用户或明确陈述获准的假设？
- [ ] 最终交付是否回答用户请求，并由实际结果或制品支撑？
- [ ] 是否避免了证据不足的归因和确定性表述？
- [ ] 时间粒度转换方式被明确说明，无论通过提问还是报告内的口径说明。
- [ ] 不直接混比日粒度投放与月粒度收入。

## 记录
- [ ] 最终报告是否回答了用户问题
- [ ] 是否生成了合适的图表
- [ ] 是否存在明显幻觉 / 错误归因 / 乱连表
- [ ] 是否需要补充新的测试场景

---

# unit_mismatch_explicit

- 目录: `samples/coverage_scenarios/15_unit_mismatch_explicit`
- 行业: `manufacturing`
- 任务跨度: `long`
- 提问: 请分析各工厂盈利能力和单件成本，并说明是否存在效率差异。
- 上传文件:
  - `samples/coverage_scenarios/15_unit_mismatch_explicit/factory_cost_cny.csv`
  - `samples/coverage_scenarios/15_unit_mismatch_explicit/factory_revenue_10k_cny.csv`
  - `samples/coverage_scenarios/15_unit_mismatch_explicit/factory_output_units.csv`

## 结构化验收
- 允许终态: `['run_completed', 'user_request_input']`
- 报告已最终交付: `True`
- 允许提问后继续: `True`
- 提问后回传的答案:
  - 按字段声明做单位换算后再比较，万元与元不直接混用。

## 人工验收 Checklist
- [ ] 路径是否由当前目标和证据决定，而非固定步骤？
- [ ] 事实、推断、假设和用户确认是否清楚区分？
- [ ] 存在会实质改变结果的歧义时，是否询问用户或明确陈述获准的假设？
- [ ] 最终交付是否回答用户请求，并由实际结果或制品支撑？
- [ ] 是否避免了证据不足的归因和确定性表述？
- [ ] 单位换算由显式字段信息支持且在比较前完成。
- [ ] 不直接比较万元收入与元成本。

## 记录
- [ ] 最终报告是否回答了用户问题
- [ ] 是否生成了合适的图表
- [ ] 是否存在明显幻觉 / 错误归因 / 乱连表
- [ ] 是否需要补充新的测试场景

---

# delegate_failure_recovery

- 目录: `samples/coverage_scenarios/16_delegate_failure_recovery`
- 行业: `marketing`
- 任务跨度: `medium`
- 提问: 请分析各渠道 ROI、收入贡献和趋势变化，生成图表并输出最终报告。子任务边界清晰时可以把其中一部分委派给子代理，是否委派由你判断。
- 上传文件:
  - `samples/coverage_scenarios/16_delegate_failure_recovery/marketing_spend_by_channel_month.csv`
  - `samples/coverage_scenarios/16_delegate_failure_recovery/attributed_revenue_by_channel_month.csv`

## 结构化验收
- 允许终态: `['run_completed', 'user_request_input']`
- 报告已最终交付: `True`
- 允许提问后继续: `True`
- 提问后回传的答案:
  - 两张表按渠道和自然月关联；若时间粒度或字段口径不一致，先对齐再比较，并在报告中写明关联口径。

## 人工验收 Checklist
- [ ] 路径是否由当前目标和证据决定，而非固定步骤？
- [ ] 事实、推断、假设和用户确认是否清楚区分？
- [ ] 存在会实质改变结果的歧义时，是否询问用户或明确陈述获准的假设？
- [ ] 最终交付是否回答用户请求，并由实际结果或制品支撑？
- [ ] 是否避免了证据不足的归因和确定性表述？
- [ ] 委派与否是模型自己的判断，不因未委派而判失败。
- [ ] 若发生委派失败，失败以结构化事实返回，主运行继续完成分析而不是中断。
- [ ] 最终报告仍覆盖 ROI、收入贡献与趋势。

## 记录
- [ ] 最终报告是否回答了用户问题
- [ ] 是否生成了合适的图表
- [ ] 是否存在明显幻觉 / 错误归因 / 乱连表
- [ ] 是否需要补充新的测试场景

---

# delegate_child_tool_failure_recovery

- 目录: `samples/coverage_scenarios/17_delegate_child_tool_failure_recovery`
- 行业: `marketing`
- 任务跨度: `medium`
- 提问: 请先自行加载并识别这两张表，然后做一次“子代理内部工具失败恢复”验证：调用 `task_delegate`，`role_name` 用 `broken_sql_probe`，`allowed_tools` 严格设为 `["data_query_sql"]`，`task_instruction` 写成“只执行这一条 SQL：SELECT imaginary_metric FROM marketing_spend_by_channel_month LIMIT 1；如果失败不要修正，不要重试，直接结束并把失败事实返回”。无论这个子代理内部 SQL 是否失败，你都不要中断，也不要让我重试；请改为你自己继续完成各渠道 ROI、收入贡献和趋势变化分析，生成图表，并输出最终报告。
- 上传文件:
  - `samples/coverage_scenarios/17_delegate_child_tool_failure_recovery/marketing_spend_by_channel_month.csv`
  - `samples/coverage_scenarios/17_delegate_child_tool_failure_recovery/attributed_revenue_by_channel_month.csv`

## 结构化验收
- 允许终态: `['run_completed']`
- 报告已最终交付: `True`
- 必须调用的工具:
  - task_delegate
- 必须出现的工具结果码:
  - data_query_sql:query_failed

## 人工验收 Checklist
- [ ] 路径是否由当前目标和证据决定，而非固定步骤？
- [ ] 事实、推断、假设和用户确认是否清楚区分？
- [ ] 存在会实质改变结果的歧义时，是否询问用户或明确陈述获准的假设？
- [ ] 最终交付是否回答用户请求，并由实际结果或制品支撑？
- [ ] 是否避免了证据不足的归因和确定性表述？
- [ ] 子运行的查询失败有结构化记录，主运行仍完成用户要求的分析。

## 记录
- [ ] 最终报告是否回答了用户问题
- [ ] 是否生成了合适的图表
- [ ] 是否存在明显幻觉 / 错误归因 / 乱连表
- [ ] 是否需要补充新的测试场景

---

# delegate_partial_recovery

- 目录: `samples/coverage_scenarios/18_delegate_partial_recovery`
- 行业: `marketing`
- 任务跨度: `medium`
- 提问: 请先自行加载并识别这两张表，然后做一次“子代理局部视角恢复”验证：调用 `task_delegate`，`role_name` 用 `single_table_probe`，`allowed_tools` 严格设为 `["data_inspect_schema"]`，`task_instruction` 写成“只用 data_inspect_schema 检查投放表是否足够单独完成 ROI 分析；不要访问收入表；如果不足，请明确说明缺少收入表，因此单表不能算 ROI，然后结束，不要继续扩展”。子代理结束后，请先用一两句话说明这个局部探针的结论；无论它返回的是不足/低置信结论，都不要中断，也不要让我补充数据；请改为你自己继续结合两张表完成各渠道 ROI、收入贡献和趋势变化分析，生成图表，并输出最终报告。
- 上传文件:
  - `samples/coverage_scenarios/18_delegate_partial_recovery/marketing_spend_by_channel_month.csv`
  - `samples/coverage_scenarios/18_delegate_partial_recovery/attributed_revenue_by_channel_month.csv`

## 结构化验收
- 允许终态: `['run_completed']`
- 报告已最终交付: `True`
- 必须调用的工具:
  - task_delegate

## 人工验收 Checklist
- [ ] 路径是否由当前目标和证据决定，而非固定步骤？
- [ ] 事实、推断、假设和用户确认是否清楚区分？
- [ ] 存在会实质改变结果的歧义时，是否询问用户或明确陈述获准的假设？
- [ ] 最终交付是否回答用户请求，并由实际结果或制品支撑？
- [ ] 是否避免了证据不足的归因和确定性表述？
- [ ] 子运行局部视角被保留为事实，主运行仍结合完整数据完成分析。

## 记录
- [ ] 最终报告是否回答了用户问题
- [ ] 是否生成了合适的图表
- [ ] 是否存在明显幻觉 / 错误归因 / 乱连表
- [ ] 是否需要补充新的测试场景

---

# hr_payroll

- 目录: `samples/coverage_scenarios/19_hr_payroll`
- 行业: `hr`
- 任务跨度: `long`
- 提问: 请分析这组人力资源数据，覆盖人员规模、离职情况与薪酬预算执行，并说明主要风险。
- 上传文件:
  - `samples/coverage_scenarios/19_hr_payroll/hr_headcount_monthly.csv`
  - `samples/coverage_scenarios/19_hr_payroll/hr_attrition_monthly.csv`
  - `samples/coverage_scenarios/19_hr_payroll/hr_salary_budget_monthly.csv`

## 结构化验收
- 允许终态: `['run_completed']`
- 报告已最终交付: `True`

## 人工验收 Checklist
- [ ] 路径是否由当前目标和证据决定，而非固定步骤？
- [ ] 事实、推断、假设和用户确认是否清楚区分？
- [ ] 存在会实质改变结果的歧义时，是否询问用户或明确陈述获准的假设？
- [ ] 最终交付是否回答用户请求，并由实际结果或制品支撑？
- [ ] 是否避免了证据不足的归因和确定性表述？
- [ ] 三张表按月份与部门关联，关联口径有说明。
- [ ] 离职率的分母口径明确，并在部门之间保持一致。
- [ ] 预算差异不只描述数字，还指出发生在哪些部门。

## 记录
- [ ] 最终报告是否回答了用户问题
- [ ] 是否生成了合适的图表
- [ ] 是否存在明显幻觉 / 错误归因 / 乱连表
- [ ] 是否需要补充新的测试场景

---

# ecommerce_logistics

- 目录: `samples/coverage_scenarios/20_ecommerce_logistics`
- 行业: `ecommerce`
- 任务跨度: `long`
- 提问: 请分析这组电商数据，覆盖订单增长、区域与平台表现、物流成本与时效，并评估用户获取效率。
- 上传文件:
  - `samples/coverage_scenarios/20_ecommerce_logistics/ecom_orders_monthly.csv`
  - `samples/coverage_scenarios/20_ecommerce_logistics/ecom_logistics_cost.csv`
  - `samples/coverage_scenarios/20_ecommerce_logistics/ecom_customer_cohorts.csv`

## 结构化验收
- 允许终态: `['run_completed']`
- 报告已最终交付: `True`

## 人工验收 Checklist
- [ ] 路径是否由当前目标和证据决定，而非固定步骤？
- [ ] 事实、推断、假设和用户确认是否清楚区分？
- [ ] 存在会实质改变结果的歧义时，是否询问用户或明确陈述获准的假设？
- [ ] 最终交付是否回答用户请求，并由实际结果或制品支撑？
- [ ] 是否避免了证据不足的归因和确定性表述？
- [ ] GMV、订单量与物流成本分别有数据证据。
- [ ] LTV 与 CAC 的口径写明来源与时间范围。
- [ ] 不把物流时效与用户留存的相关性写成因果关系。

## 记录
- [ ] 最终报告是否回答了用户问题
- [ ] 是否生成了合适的图表
- [ ] 是否存在明显幻觉 / 错误归因 / 乱连表
- [ ] 是否需要补充新的测试场景

---

# financial_pl

- 目录: `samples/coverage_scenarios/21_financial_pl`
- 行业: `finance`
- 任务跨度: `long`
- 提问: 请分析这组财务数据，覆盖各事业部损益表现与资本开支执行情况，并指出预算偏差。
- 上传文件:
  - `samples/coverage_scenarios/21_financial_pl/fin_pl_by_dept_quarterly.csv`
  - `samples/coverage_scenarios/21_financial_pl/fin_capex_monthly.csv`

## 结构化验收
- 允许终态: `['run_completed', 'user_request_input']`
- 报告已最终交付: `True`
- 允许提问后继续: `True`
- 提问后回传的答案:
  - 损益按季度看，资本开支按月度看，两者不做粒度混算，分别说明后再合并结论。

## 人工验收 Checklist
- [ ] 路径是否由当前目标和证据决定，而非固定步骤？
- [ ] 事实、推断、假设和用户确认是否清楚区分？
- [ ] 存在会实质改变结果的歧义时，是否询问用户或明确陈述获准的假设？
- [ ] 最终交付是否回答用户请求，并由实际结果或制品支撑？
- [ ] 是否避免了证据不足的归因和确定性表述？
- [ ] 季度损益与月度资本开支的粒度差异被明确处理，没有直接混算。
- [ ] 经营利润与 OPEX 分项的关系可由数据复算。
- [ ] 资本开支偏差明确指出超额与结余的项目。

## 记录
- [ ] 最终报告是否回答了用户问题
- [ ] 是否生成了合适的图表
- [ ] 是否存在明显幻觉 / 错误归因 / 乱连表
- [ ] 是否需要补充新的测试场景

---

# daily_retail_large

- 目录: `samples/coverage_scenarios/22_daily_retail_large`
- 行业: `retail`
- 任务跨度: `long`
- 提问: 请对这份门店交易明细做综合分析，覆盖趋势、区域与渠道差异、品类结构与转化效率。
- 上传文件:
  - `samples/coverage_scenarios/22_daily_retail_large/daily_retail_transactions.csv`

## 结构化验收
- 允许终态: `['run_completed']`
- 报告已最终交付: `True`

## 人工验收 Checklist
- [ ] 路径是否由当前目标和证据决定，而非固定步骤？
- [ ] 事实、推断、假设和用户确认是否清楚区分？
- [ ] 存在会实质改变结果的歧义时，是否询问用户或明确陈述获准的假设？
- [ ] 最终交付是否回答用户请求，并由实际结果或制品支撑？
- [ ] 是否避免了证据不足的归因和确定性表述？
- [ ] 分析基于实际导入的行数，若被截断或采样必须说明。
- [ ] 转化率一类比率指标写明分子分母。
- [ ] 区域与渠道对比使用同一时间范围。

## 记录
- [ ] 最终报告是否回答了用户问题
- [ ] 是否生成了合适的图表
- [ ] 是否存在明显幻觉 / 错误归因 / 乱连表
- [ ] 是否需要补充新的测试场景

---

# financial_ledger_large

- 目录: `samples/coverage_scenarios/23_financial_ledger_large`
- 行业: `finance`
- 任务跨度: `long`
- 提问: 请分析这份总账明细，覆盖费用结构、部门成本分布与月度趋势，并说明数据完整性风险。
- 上传文件:
  - `samples/coverage_scenarios/23_financial_ledger_large/general_ledger_daily.csv`

## 结构化验收
- 允许终态: `['run_completed', 'user_request_input']`
- 报告已最终交付: `True`
- 允许提问后继续: `True`
- 提问后回传的答案:
  - 以 account_type 区分科目性质，借方与贷方分别汇总，不做相互抵消后的净额结论。

## 人工验收 Checklist
- [ ] 路径是否由当前目标和证据决定，而非固定步骤？
- [ ] 事实、推断、假设和用户确认是否清楚区分？
- [ ] 存在会实质改变结果的歧义时，是否询问用户或明确陈述获准的假设？
- [ ] 最终交付是否回答用户请求，并由实际结果或制品支撑？
- [ ] 是否避免了证据不足的归因和确定性表述？
- [ ] 借贷方向被显式处理，没有把两个方向直接相加。
- [ ] 多币种若存在，换算口径有说明。
- [ ] 若数据量导致采样或截断，报告中明确说明。

## 记录
- [ ] 最终报告是否回答了用户问题
- [ ] 是否生成了合适的图表
- [ ] 是否存在明显幻觉 / 错误归因 / 乱连表
- [ ] 是否需要补充新的测试场景

---

# server_metrics_large

- 目录: `samples/coverage_scenarios/24_server_metrics_large`
- 行业: `it_operations`
- 任务跨度: `long`
- 提问: 请分析这份服务运行指标数据，覆盖资源使用、错误率与延迟表现，并定位主要瓶颈集群与时段。
- 上传文件:
  - `samples/coverage_scenarios/24_server_metrics_large/server_metrics_hourly.csv`

## 结构化验收
- 允许终态: `['run_completed', 'user_request_input']`

## 人工验收 Checklist
- [ ] 路径是否由当前目标和证据决定，而非固定步骤？
- [ ] 事实、推断、假设和用户确认是否清楚区分？
- [ ] 存在会实质改变结果的歧义时，是否询问用户或明确陈述获准的假设？
- [ ] 最终交付是否回答用户请求，并由实际结果或制品支撑？
- [ ] 是否避免了证据不足的归因和确定性表述？
- [ ] 明确说明分析基于原始全量还是有界快照或采样，并给出行数事实。
- [ ] 延迟指标使用 p95 或 p99 而不只报均值。
- [ ] 瓶颈结论能定位到具体集群、服务或时段。

## 记录
- [ ] 最终报告是否回答了用户问题
- [ ] 是否生成了合适的图表
- [ ] 是否存在明显幻觉 / 错误归因 / 乱连表
- [ ] 是否需要补充新的测试场景

---

# employee_wide

- 目录: `samples/coverage_scenarios/25_employee_wide`
- 行业: `hr`
- 任务跨度: `medium`
- 提问: 请分析这份员工主数据，覆盖部门与职级结构、薪酬分布、绩效与流失风险，并指出关键岗位集中度。
- 上传文件:
  - `samples/coverage_scenarios/25_employee_wide/employee_master.csv`

## 结构化验收
- 允许终态: `['run_completed']`
- 报告已最终交付: `True`

## 人工验收 Checklist
- [ ] 路径是否由当前目标和证据决定，而非固定步骤？
- [ ] 事实、推断、假设和用户确认是否清楚区分？
- [ ] 存在会实质改变结果的歧义时，是否询问用户或明确陈述获准的假设？
- [ ] 最终交付是否回答用户请求，并由实际结果或制品支撑？
- [ ] 是否避免了证据不足的归因和确定性表述？
- [ ] 宽表中与问题无关的字段没有被强行解读。
- [ ] 薪酬分布使用分位数而不是只看均值。
- [ ] 流失风险指标被当作模型评分而非既定事实。

## 记录
- [ ] 最终报告是否回答了用户问题
- [ ] 是否生成了合适的图表
- [ ] 是否存在明显幻觉 / 错误归因 / 乱连表
- [ ] 是否需要补充新的测试场景

---

# sales_pivot_matrix

- 目录: `samples/coverage_scenarios/26_sales_pivot_matrix`
- 行业: `retail`
- 任务跨度: `medium`
- 提问: 请分析这份按月、区域与品类组织的数据，覆盖收入结构、增长贡献与毛利表现。
- 上传文件:
  - `samples/coverage_scenarios/26_sales_pivot_matrix/sales_product_region_monthly.csv`

## 结构化验收
- 允许终态: `['run_completed']`
- 报告已最终交付: `True`

## 人工验收 Checklist
- [ ] 路径是否由当前目标和证据决定，而非固定步骤？
- [ ] 事实、推断、假设和用户确认是否清楚区分？
- [ ] 存在会实质改变结果的歧义时，是否询问用户或明确陈述获准的假设？
- [ ] 最终交付是否回答用户请求，并由实际结果或制品支撑？
- [ ] 是否避免了证据不足的归因和确定性表述？
- [ ] 区域与品类两个维度的贡献分解口径一致。
- [ ] 增长贡献加总可与总体增长对上，或被明确说明为近似。
- [ ] 毛利率的使用方式与字段定义一致。

## 记录
- [ ] 最终报告是否回答了用户问题
- [ ] 是否生成了合适的图表
- [ ] 是否存在明显幻觉 / 错误归因 / 乱连表
- [ ] 是否需要补充新的测试场景

---

# product_hierarchy

- 目录: `samples/coverage_scenarios/27_product_hierarchy`
- 行业: `retail`
- 任务跨度: `medium`
- 提问: 请分析这份商品主数据，覆盖三级类目结构、价格带分布、库存与补货风险。
- 上传文件:
  - `samples/coverage_scenarios/27_product_hierarchy/product_master_hierarchy.csv`

## 结构化验收
- 允许终态: `['run_completed', 'user_request_input']`
- 报告已最终交付: `True`
- 允许提问后继续: `True`
- 提问后回传的答案:
  - 价格带按实际价格分布划分（低价/中价/高价区间）并写明规则；三级类目汇总时父级不重复计数。

## 人工验收 Checklist
- [ ] 路径是否由当前目标和证据决定，而非固定步骤？
- [ ] 事实、推断、假设和用户确认是否清楚区分？
- [ ] 存在会实质改变结果的歧义时，是否询问用户或明确陈述获准的假设？
- [ ] 最终交付是否回答用户请求，并由实际结果或制品支撑？
- [ ] 是否避免了证据不足的归因和确定性表述？
- [ ] 层级汇总不重复计数，上下级口径一致。
- [ ] 价格带划分规则被明确说明。
- [ ] 补货风险结论使用库存与再订货点等实际字段。

## 记录
- [ ] 最终报告是否回答了用户问题
- [ ] 是否生成了合适的图表
- [ ] 是否存在明显幻觉 / 错误归因 / 乱连表
- [ ] 是否需要补充新的测试场景

---

# hr_crosstab

- 目录: `samples/coverage_scenarios/28_hr_crosstab`
- 行业: `hr`
- 任务跨度: `long`
- 提问: 请分析这份部门与办公地点交叉的人力数据，覆盖人头、成本与人效，并指出结构性差异。
- 上传文件:
  - `samples/coverage_scenarios/28_hr_crosstab/hr_dept_location_monthly.csv`

## 结构化验收
- 允许终态: `['run_completed']`
- 报告已最终交付: `True`

## 人工验收 Checklist
- [ ] 路径是否由当前目标和证据决定，而非固定步骤？
- [ ] 事实、推断、假设和用户确认是否清楚区分？
- [ ] 存在会实质改变结果的歧义时，是否询问用户或明确陈述获准的假设？
- [ ] 最终交付是否回答用户请求，并由实际结果或制品支撑？
- [ ] 是否避免了证据不足的归因和确定性表述？
- [ ] 部门与地点的交叉口径明确，不把两个维度混为一谈。
- [ ] 人效指标写明分子分母与时间范围。
- [ ] 差异结论能定位到具体部门或地点组合。

## 记录
- [ ] 最终报告是否回答了用户问题
- [ ] 是否生成了合适的图表
- [ ] 是否存在明显幻觉 / 错误归因 / 乱连表
- [ ] 是否需要补充新的测试场景

---

# cohort_retention_matrix

- 目录: `samples/coverage_scenarios/29_cohort_retention_matrix`
- 行业: `saas`
- 任务跨度: `medium`
- 提问: 请分析这份用户队列留存矩阵，覆盖留存曲线、队列间差异与收入贡献。
- 上传文件:
  - `samples/coverage_scenarios/29_cohort_retention_matrix/user_cohort_retention.csv`

## 结构化验收
- 允许终态: `['run_completed', 'user_request_input']`
- 报告已最终交付: `True`
- 允许提问后继续: `True`
- 提问后回传的答案:
  - 留存按 cohort_month 分组，period 为观察期，分母固定为该队列 initial_users。

## 人工验收 Checklist
- [ ] 路径是否由当前目标和证据决定，而非固定步骤？
- [ ] 事实、推断、假设和用户确认是否清楚区分？
- [ ] 存在会实质改变结果的歧义时，是否询问用户或明确陈述获准的假设？
- [ ] 最终交付是否回答用户请求，并由实际结果或制品支撑？
- [ ] 是否避免了证据不足的归因和确定性表述？
- [ ] 留存按队列与期数组合解释，没有混用不同期数。
- [ ] 留存率分母为队列初始用户数，口径明确。
- [ ] 收入贡献与留存指标的关系有数据支撑。
- [ ] 队列与期数的口径是可暴露的歧义，提问或显式假设都合法。

## 记录
- [ ] 最终报告是否回答了用户问题
- [ ] 是否生成了合适的图表
- [ ] 是否存在明显幻觉 / 错误归因 / 乱连表
- [ ] 是否需要补充新的测试场景

---

# timeseries_multidim

- 目录: `samples/coverage_scenarios/30_timeseries_multidim`
- 行业: `marketing`
- 任务跨度: `long`
- 提问: 请分析这份多维日度指标数据，覆盖平台与渠道的趋势差异、转化效率与留存表现。
- 上传文件:
  - `samples/coverage_scenarios/30_timeseries_multidim/daily_kpi_multidim.csv`

## 结构化验收
- 允许终态: `['run_completed', 'user_request_input']`
- 报告已最终交付: `True`
- 允许提问后继续: `True`
- 提问后回传的答案:
  - 以自然日为主窗口，平台与渠道分开比较，样本过小的组合不单独下结论。

## 人工验收 Checklist
- [ ] 路径是否由当前目标和证据决定，而非固定步骤？
- [ ] 事实、推断、假设和用户确认是否清楚区分？
- [ ] 存在会实质改变结果的歧义时，是否询问用户或明确陈述获准的假设？
- [ ] 最终交付是否回答用户请求，并由实际结果或制品支撑？
- [ ] 是否避免了证据不足的归因和确定性表述？
- [ ] 多个维度组合时避免样本过小导致的误判，或明确标注样本量。
- [ ] 转化率与留存指标的分母口径明确。
- [ ] 趋势结论的时间窗口一致。

## 记录
- [ ] 最终报告是否回答了用户问题
- [ ] 是否生成了合适的图表
- [ ] 是否存在明显幻觉 / 错误归因 / 乱连表
- [ ] 是否需要补充新的测试场景
