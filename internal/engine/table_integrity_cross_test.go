package engine

import (
	"strings"
	"testing"
)

func TestTableLiteralExpandedStatisticalProtection(t *testing.T) {
	shouldProtect := []string{
		// 原有兼容
		"123", "-0.086", ".086", "2.37e-6", "99.9%", "12‰", "ID002", "AB008",
		// 经管回归标准误与星标
		"(0.082)", "[0.014]", "(-0.284)", "(.014)", "-0.086***", ".086*", "-0.284(0.272)", "-0.284 (0.272)",
		// 生医临床统计：IQR/CI、均值±标准差、计数(%)、分数、双标 p 值
		"31.5 [25.6 to 36.6]", "48.7 ± 8.9", "2 (3.9)", "45 (32.1%)", "0.82 (0.70–0.96)",
		"6/6", "1/(449-128)", "0.027*0.002†", "8.43†", "p < 0.001", "P = 0.042", "N = 235", "N=235", "n = 51",
		// 化学/晶体学不确定度与白名单科学单位
		"0.0093(4)", "99.97(1)%", "100(2) K", "780.5(3) Å3", "0.71073 Å", "2.980 Mg/m3", "10.532 mm-1",
		// 计算机消融均值±标准差、参数量与性能单位
		"7.54 (7.72±0.16)", "20.0 ± 1.5", "87.1±.0", "50 MHz", "12.5 ms", "3.2 GB/s",
		"125.0M", "0.1M", "7B", "1.5T", "100K", "1/min", "0.5/s",
		// 独立比较式（含 Markdown 转义）与短符号/比值等式
		"< 0.001", `\< 0.001`, `\> 0.05`, "≤ 0.01", "≥ 100", "G = 175", "G=70", "K/n = 0.001", "K/n=0.019", "α = 0.05",
		// 纯数字逗号序列（如 XRD 衍射峰）
		"7.52, 10.56, 12.88, 14.56, 16.61, 18.61, 22.26, 24.64, 26.79",
		// 补充常见带空格百分/千分号、精密时间、多段斜杠比与纯数值空格元组
		"100.0 %", "12 ‰", "0.001 s", "0.2 s", "1.5 min", "0.25 h",
		"1014 / 0 / 61", "52.0/28.0/44.5", "4.63 176.12 26.289", "-0.12 0.34 -0.56",
		// 精确大小写核素/周期表编码
		"3Li", "19K", "13C", "235U",
	}
	for _, s := range shouldProtect {
		if !isProtectedTableLiteral(s) {
			t.Errorf("expected statistical/scientific literal %q to be protected", s)
		}
	}

	mustNotProtect := []string{
		"",
		"Value",
		"Treatment A (n = 51)",
		"Placebo group (n = 49)",
		"1–2 years",
		"Stage 3b cohort",
		"18 layers",
		"1 2 3",
		"16 ions",
		"2 days",
		"3 months",
		"Model A (baseline)",
		"Table 1",
		"Fig. 2",
		"1st",
		"2nd",
		"3rd",
		"4th",
		"20s",
		"2 d",
		"5 h",
		"3 samples",
		"p value",
		"100 apples",
		"3Xx", // 非法元素符号
		"Control + Catalyst 1",
		"Fe-doped framework",
		"7.20-7.40, 10.30–10.50, slight shifts at higher angles",
		"Source: Author, Coauthor, and Collaborator (2018a, Supplemental Appendix).",
		"Age = 30",
	}
	for _, s := range mustNotProtect {
		if isProtectedTableLiteral(s) {
			t.Errorf("prose/non-literal %q MUST NOT be frozen as table literal", s)
		}
	}
}

func TestFreezeForTranslationProtectsCrossDisciplineTableCells(t *testing.T) {
	md := "| Characteristic | Group A | Group B | P value |\n" +
		"| --- | --- | --- | --- |\n" +
		"| Age (years) | 48.7 ± 8.9 | 31.5 [25.6 to 36.6] | 0.027*0.002† |\n" +
		"| Treatment A (n = 51) | 2 (3.9) | -0.284(0.272) | p < 0.001 |\n" +
		"| Lattice temp | 100(2) K | 0.0093(4) | 6/6 |\n"

	f := freezeForTranslation(md)
	for _, frozenVal := range []string{
		"48.7 ± 8.9", "31.5 [25.6 to 36.6]", "0.027*0.002†",
		"2 (3.9)", "-0.284(0.272)", "p < 0.001",
		"100(2) K", "0.0093(4)", "6/6",
	} {
		if strings.Contains(f.Text, frozenVal) {
			t.Errorf("expected %q to be frozen in model prompt, got:\n%s", frozenVal, f.Text)
		}
	}
	for _, proseVal := range []string{"Age (years)", "Treatment A (n = 51)", "Lattice temp"} {
		if !strings.Contains(f.Text, proseVal) {
			t.Errorf("expected prose cell %q to remain translatable, got:\n%s", proseVal, f.Text)
		}
	}
	if Unfreeze(f.Text, f.Mapping) != md {
		t.Fatalf("Unfreeze round-trip mismatch")
	}

	// 合法翻译散文格应通过；篡改统计格数值必须拦截
	goodDst := strings.Replace(md, "Age (years)", "年龄（岁）", 1)
	goodDst = strings.Replace(goodDst, "Treatment A (n = 51)", "处理组 A（n = 51）", 1)
	if !validRestoredTable(md, goodDst) {
		t.Fatalf("valid translated prose table rejected")
	}
	badDst := strings.Replace(goodDst, "31.5 [25.6 to 36.6]", "31.5 [25.6 to 39.6]", 1)
	if validRestoredTable(md, badDst) {
		t.Fatalf("tampered IQR cell should have been rejected")
	}
	badSE := strings.Replace(goodDst, "-0.284(0.272)", "-0.284(0.279)", 1)
	if validRestoredTable(md, badSE) {
		t.Fatalf("tampered SE cell should have been rejected")
	}
}
