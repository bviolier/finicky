const ESCAPED_ASTERISK_PLACEHOLDER = "\u0000";
const PLACEHOLDER_REGEX = /\u0000/g;
const MAX_REGEX_CACHE_SIZE = 1024;
const wildcardRegexCache = new Map<string, RegExp>();

function compileWildcard(pattern: string): RegExp {
  const cached = wildcardRegexCache.get(pattern);
  if (cached) {
    return cached;
  }

  // First handle escaped asterisks by temporarily replacing them
  const patternWithEscapedAsterisks = pattern.replace(
    /\\\*/g,
    ESCAPED_ASTERISK_PLACEHOLDER
  );

  // Then escape all special regex chars except asterisk
  let escaped = patternWithEscapedAsterisks.replace(
    /[.+?^${}()|[\]\\]/g,
    "\\$&"
  );

  // If pattern doesn't start with a protocol, make it match common protocols
  if (!/^\w+:/.test(pattern)) {
    // If pattern starts with *, don't add protocol matching
    if (!pattern.startsWith("*")) {
      escaped = `(?:https?:|ftp:|mailto:|file:|tel:|sms:|data:)?(?:\/\/)?${escaped}`;
    }
  } else {
    // If it's a protocol pattern, make sure to escape the forward slashes
    escaped = escaped.replace(/\//g, "\\/");
    // If it ends with //, make it match anything after
    if (escaped.endsWith("\\/\\/")) {
      escaped += ".*";
    }
  }

  // Replace unescaped asterisks with non-greedy match to prevent over-matching
  const regexPattern = escaped.replace(/\*/g, ".*?");

  // Finally, restore the escaped asterisks as literal asterisks
  const finalPattern = regexPattern.replace(PLACEHOLDER_REGEX, "\\*");

  // Add start and end anchors to ensure full string match
  const regex = new RegExp(`^${finalPattern}$`);

  if (wildcardRegexCache.size >= MAX_REGEX_CACHE_SIZE) {
    wildcardRegexCache.clear();
  }
  wildcardRegexCache.set(pattern, regex);
  return regex;
}

export function matchWildcard(pattern: string, str: string): boolean {
  try {
    if (!pattern.includes("*")) {
      return pattern === str;
    }

    return compileWildcard(pattern).test(str);
  } catch (error) {
    console.warn("Invalid wildcard pattern:", pattern, error);
    return false;
  }
}
