import { MAX_FINDINGS, MAX_REVIEW_CHARS } from "./review-output.mjs";

const SECTIONS = ["Must fix", "Should fix", "Nice to have"];
const PREAMBLE = "What this change does:";
const REFERENCE = /`([^`\n]+?):L(\d+)(?:-L?(\d+))?`/;
const PLAIN_REFERENCE = /([^\s`()]+):L(\d+)(?:-L?(\d+))?/;

function sectionName(line) {
  const heading = line.match(/^#{1,6}\s*(Must fix|Should fix|Nice to have)\s*:?\s*$/i);
  const bold = line.match(/^\*\*(Must fix|Should fix|Nice to have):\*\*/i);
  const value = heading?.[1] || bold?.[1];
  if (!value) return null;
  return SECTIONS.find((section) => section.toLowerCase() === value.toLowerCase());
}

function findingTitle(firstLine) {
  return firstLine.match(/^\d+\.\s+\*\*(.+?)\*\*/)?.[1]?.trim() || "";
}

function findingReference(lines) {
  for (const line of lines) {
    const match = line.match(REFERENCE) ?? line.match(PLAIN_REFERENCE);
    if (!match) continue;
    return {
      path: match[1],
      start: Number(match[2]),
      end: Number(match[3] || match[2]),
    };
  }
  return null;
}

function normalized(value) {
  return value.toLowerCase().replace(/\s+/g, " ").trim();
}

function findingProblem(lines) {
  const start = lines.findIndex((line) =>
    /^\s*-\s*\*\*Problem:\*\*/.test(line),
  );
  if (start === -1) return "";
  const problem = [lines[start].replace(/^\s*-\s*\*\*Problem:\*\*\s*/, "")];
  for (const line of lines.slice(start + 1)) {
    if (/^\s*-\s*\*\*/.test(line) || /^\d+\.\s+/.test(line)) break;
    if (line.trim()) problem.push(line.trim());
  }
  return normalized(problem.join(" "));
}

function parseReview(text) {
  const result = {
    text,
    preamble: "",
    findings: [],
    noFindings: false,
    checked: [],
    notChecked: [],
  };
  let section = null;
  let current = null;
  let inChecked = false;
  let inPreamble = false;

  for (const [index, line] of text.split("\n").entries()) {
    if (index === 0 && line.startsWith(PREAMBLE)) {
      result.preamble = line.slice(PREAMBLE.length).trim();
      inPreamble = true;
      continue;
    }
    if (inPreamble) {
      if (!line.trim() || sectionName(line) ||
          /^Looks good\. Ship\./.test(line) ||
          /^Verdict:/.test(line) ||
          /^Not checked:/.test(line) ||
          /^\d+\.\s+/.test(line)) {
        inPreamble = false;
      } else {
        result.preamble = `${result.preamble} ${line.trim()}`.trim();
        continue;
      }
    }
    const nextSection = sectionName(line);
    if (nextSection) {
      section = nextSection;
      current = null;
      inChecked = false;
      continue;
    }
    if (/^Looks good\. Ship\./.test(line)) {
      result.noFindings = true;
      inChecked = true;
      current = null;
      const checked = line.replace(/^Looks good\. Ship\.\s*/, "").trim();
      if (checked) result.checked.push(checked);
      continue;
    }
    if (/^Verdict:/.test(line)) {
      current = null;
      inChecked = false;
      continue;
    }
    if (/^Not checked:/.test(line)) {
      result.notChecked.push(line.replace(/^Not checked:\s*/, "").trim());
      current = null;
      inChecked = false;
      continue;
    }
    if (inChecked) {
      if (line.trim()) result.checked.push(line.trim());
      continue;
    }

    const finding = line.match(/^\d+\.\s+(.*)$/);
    if (finding && section) {
      current = {
        section,
        lines: [line],
        title: findingTitle(line),
      };
      result.findings.push(current);
      continue;
    }
    if (current) {
      current.lines.push(line);
    }
  }

  for (const finding of result.findings) {
    finding.reference = findingReference(finding.lines);
    finding.problem = findingProblem(finding.lines);
  }
  return result;
}

function rangesOverlap(left, right) {
  return left.start <= right.end && right.start <= left.end;
}

function dedupeFindings(reviews) {
  const groups = new Map();

  for (const review of reviews) {
    for (const finding of review.findings) {
      finding.chunk = review.chunk;
      if (!finding.reference) {
        return {
          ok: false,
          reason: "malformed",
          detail: "a finding has no file/line reference",
        };
      }
      const { path } = finding.reference;
      const group = groups.get(path) || [];
      const title = normalized(finding.title);
      const problem = finding.problem;
      const duplicate = group.find((existing) =>
        existing.chunk !== finding.chunk &&
        rangesOverlap(existing.reference, finding.reference) &&
        ((title && title === existing.title) ||
          (problem && problem === existing.problem)),
      );
      if (duplicate) {
        // Keep one wording and the highest severity across chunks.
        if (SECTIONS.indexOf(finding.section) < SECTIONS.indexOf(duplicate.section)) {
          duplicate.section = finding.section;
        }
        continue;
      }
      group.push({
        ...finding,
        title,
        problem,
        lines: [...finding.lines],
      });
      groups.set(path, group);
    }
  }
  return { ok: true, findings: [...groups.values()].flat() };
}

function clip(text, max) {
  return text.length > max ? `${text.slice(0, max - 3)}...` : text;
}

function uniqueNotes(notes) {
  return [...new Set(
    notes
      .filter(Boolean)
      .map((note) => note.trim())
      .filter(Boolean)
      .map((note) => clip(note, 500)),
  )].slice(0, 8);
}

function mergedPreamble(parsed, partial) {
  if (parsed.length === 1 && !partial) {
    const text = parsed[0].preamble || "The change was reviewed.";
    return `${PREAMBLE} ${text}`;
  }
  const clauses = parsed
    .map((review) => review.preamble)
    .filter(Boolean)
    .map((text) => clip(text, 350));
  const summary = clauses.length > 0
    ? clauses.join("; ")
    : "The change was reviewed in deterministic chunks";
  return partial
    ? `${PREAMBLE} ${summary}. Results are merged from ${parsed.length} reviewed chunk(s); see Not checked for coverage limits.`
    : `${PREAMBLE} ${summary}. The review was split into ${parsed.length} deterministic chunks; results are merged below.`;
}

function mergedChecked(parsed, partial) {
  if (partial) {
    return "Looks good. Ship. Checked the reviewed portions of the change; see Not checked for what was not reviewed.";
  }
  const checked = parsed
    .map((review) => review.checked.join(" ").replace(/\s+/g, " ").trim())
    .filter(Boolean)
    .map((text) => clip(text, 1000))
    .join("; ");
  if (!checked) {
    return `Looks good. Ship. Checked ${parsed.length} deterministic diff chunk(s); no findings remained after merging.`;
  }
  const suffix = parsed.length > 1 ? ` Combined across ${parsed.length} chunks.` : "";
  return `Looks good. Ship. ${checked}${suffix}`;
}

/**
 * Merge one or more contract-valid reviews into one contract-valid review.
 * Findings are deduplicated only across chunks (by path, line, and title or
 * body), renumbered, and capped; chunk preambles, verdicts and Not checked
 * lines never stack up in the comment.
 */
export function aggregateReviewTexts(reviews, { notes = [], hardLimited = false } = {}) {
  const parsed = reviews
    .filter(Boolean)
    .map((review, index) => {
      const text = typeof review === "string" ? review : review.text;
      const parsedReview = parseReview(text);
      parsedReview.chunk = typeof review === "object" &&
        Number.isInteger(review.chunk) ? review.chunk : index;
      return parsedReview;
    });
  if (parsed.length === 0) {
    return { ok: false, reason: "malformed", detail: "no chunk reviews" };
  }
  for (const review of parsed) {
    if (!review.noFindings && review.findings.length === 0) {
      return {
        ok: false,
        reason: "malformed",
        detail: "a chunk had findings but none could be parsed",
      };
    }
  }

  // Notes say what was not reviewed, so the merged text must not repeat a
  // chunk's own claim that it checked the complete diff.
  const partial = hardLimited || notes.length > 0;

  const deduped = dedupeFindings(parsed);
  if (!deduped.ok) return deduped;
  const findings = deduped.findings;
  const ordered = [];
  for (const section of SECTIONS) {
    for (const finding of findings) {
      if (finding.section === section) ordered.push(finding);
    }
  }

  // A single reviewed chunk is already contract-valid; preserve its summary,
  // checked text and findings unless a hard-limit note must be added.
  if (parsed.length === 1 && !partial) {
    return { ok: true, text: parsed[0].text };
  }

  const baseNotes = uniqueNotes([
    ...notes,
    ...parsed.flatMap((review) => review.notChecked),
  ]);

  const render = (selected) => {
    const omitted = ordered.length - selected.length;
    const output = [mergedPreamble(parsed, partial)];
    if (selected.length > 0) {
      let number = 0;
      for (const section of SECTIONS) {
        const sectionFindings = selected.filter((finding) => finding.section === section);
        if (sectionFindings.length === 0) continue;
        output.push(`### ${section}`);
        for (const finding of sectionFindings) {
          number += 1;
          const lines = [...finding.lines];
          lines[0] = lines[0].replace(/^\d+\./, `${number}.`);
          while (lines.length > 1 && !lines[lines.length - 1].trim()) lines.pop();
          output.push(...lines);
        }
      }
      output.push(
        number === 1
          ? "Verdict: fix 1 first."
          : `Verdict: fix 1 and ${Math.min(2, number)} first.`,
      );
    } else {
      output.push(mergedChecked(parsed, partial));
    }

    const notChecked = uniqueNotes([
      ...baseNotes,
      omitted > 0
        ? `${omitted} additional finding(s) were omitted by the review size/finding limit.`
        : "",
    ]);
    if (notChecked.length > 0) {
      output.push(`Not checked: ${notChecked.join(" ")}`);
    }
    return output.join("\n");
  };

  if (ordered.length === 0) {
    const text = render([]);
    if (text.length <= MAX_REVIEW_CHARS) return { ok: true, text };
    return {
      ok: false,
      reason: "output_limit",
      detail: "merged clean review exceeds the 20,000-character review limit",
    };
  }

  let selected = ordered.slice(0, MAX_FINDINGS);
  while (selected.length > 0) {
    const text = render(selected);
    if (text.length <= MAX_REVIEW_CHARS) return { ok: true, text };
    selected = selected.slice(0, -1);
  }

  return {
    ok: false,
    reason: "output_limit",
    detail: "merged findings exceed the 20,000-character review limit",
  };
}

export { parseReview };