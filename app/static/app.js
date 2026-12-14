"use strict";

const form = document.querySelector("#shorten-form");
const destination = document.querySelector("#destination");
const submitButton = document.querySelector("#shorten-button");
const error = document.querySelector("#error");
const status = document.querySelector("#status");
const result = document.querySelector("#result");
const shortLink = document.querySelector("#short-link");
const copyButton = document.querySelector("#copy-button");
const copyValue = document.querySelector("#copy-value");
const destinationSummary = document.querySelector("#destination-summary");
let submitting = false;

async function describePolicy() {
  try {
    const response = await fetch("/ui-config");
    if (!response.ok) return;
    const config = await response.json();
    if (config.destination_policy === "allowlist") {
      document.querySelector("#destination-hint").textContent =
        "This service accepts HTTP or HTTPS links to approved sites only.";
    }
  } catch {
    // The hint is optional. The service always validates the destination.
  }
}

describePolicy();

function httpURL(value) {
  const parsed = new URL(value);
  if (!["http:", "https:"].includes(parsed.protocol) || parsed.username || parsed.password) {
    throw new Error("Enter an HTTP or HTTPS URL without a username or password.");
  }
  return parsed;
}

function setPending(pending) {
  submitting = pending;
  submitButton.disabled = pending;
  destination.disabled = pending;
  submitButton.textContent = pending ? "Creating link…" : "Shorten URL";
  form.setAttribute("aria-busy", String(pending));
}

function showError(message) {
  error.textContent = message;
  error.hidden = false;
  status.textContent = "";
}

form.addEventListener("submit", async (event) => {
  event.preventDefault();
  if (submitting) return;
  const url = destination.value.trim();
  error.hidden = true;
  result.hidden = true;
  copyValue.hidden = true;
  try {
    httpURL(url);
  } catch {
    showError("Enter a complete HTTP or HTTPS URL, such as https://example.com/page.");
    destination.focus();
    return;
  }

  setPending(true);
  status.textContent = "Creating your short link…";
  const controller = new AbortController();
  const timeout = setTimeout(() => controller.abort(), 15000);
  try {
    const response = await fetch("/links", {
      method: "POST",
      headers: { "Content-Type": "application/json", Accept: "application/json" },
      body: JSON.stringify({ url }),
      signal: controller.signal,
    });
    const body = await response.json();
    if (!response.ok) {
      throw new Error(typeof body.detail === "string" ? body.detail : "The URL could not be saved. Check it and try again.");
    }
    if (typeof body.redirect_path !== "string" || !/^\/r\/[A-Za-z0-9_-]{12}$/.test(body.redirect_path)) {
      throw new Error("The server returned an unexpected response. Please try again.");
    }
    const generatedURL = new URL(body.redirect_path, window.location.origin).href;
    shortLink.href = generatedURL;
    shortLink.textContent = generatedURL;
    copyValue.value = generatedURL;
    destinationSummary.textContent = "Destination: " + url;
    copyButton.textContent = "Copy link";
    result.hidden = false;
    status.textContent = "Your short link is ready.";
  } catch (failure) {
    if (failure.name === "AbortError") {
      showError("The request took too long. Check that the app is running, then try again.");
    } else if (failure instanceof TypeError || failure instanceof SyntaxError) {
      showError("Could not reach the app. Check that it is running, then try again.");
    } else {
      showError(failure.message || "Could not create the link. Please try again.");
    }
  } finally {
    clearTimeout(timeout);
    setPending(false);
  }
});

copyButton.addEventListener("click", async () => {
  try {
    if (!navigator.clipboard) throw new Error("Clipboard unavailable");
    await navigator.clipboard.writeText(copyValue.value);
    copyButton.textContent = "Copied!";
    status.textContent = "Short link copied to the clipboard.";
  } catch {
    copyValue.hidden = false;
    copyValue.focus();
    copyValue.select();
    status.textContent = "The link is selected. Press Ctrl+C to copy it.";
  }
});
