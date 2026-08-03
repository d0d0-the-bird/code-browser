let pending = 0;
let pendingListener = function () {};

function notifyPending() {
  pendingListener(pending);
}

export function setPendingListener(listener) {
  pendingListener = typeof listener === "function" ? listener : function () {};
  notifyPending();
}

export function errorMessage(error) {
  return error && error.message ? error.message : "An unexpected error occurred.";
}

function requestError(message, status) {
  const error = new Error(message);
  error.status = status;
  return error;
}

export async function requestJson(path, options) {
  const tracked = !(options && options.silent);
  if (tracked) {
    pending += 1;
    notifyPending();
  }
  try {
    const response = await fetch(path, { headers: { Accept: "application/json" } });
    let data;
    try {
      data = await response.json();
    } catch (_) {
      throw requestError(response.ok ? "The server returned invalid JSON." : `Request failed (${response.status}).`, response.status);
    }
    if (!response.ok) throw requestError(data && data.error ? data.error : `Request failed (${response.status}).`, response.status);
    return data;
  } catch (error) {
    if (error instanceof TypeError) throw new Error("Unable to reach the local code browser.");
    throw error;
  } finally {
    if (tracked) {
      pending -= 1;
      notifyPending();
    }
  }
}
