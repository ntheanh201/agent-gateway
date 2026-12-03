import { useRouteError, isRouteErrorResponse } from "react-router-dom";

export function RouteErrorPage() {
  const error = useRouteError();
  let message = "Sorry, something went wrong";
  let detail = "";
  if (isRouteErrorResponse(error)) {
    message = error.statusText || message;
    detail = error.status ? String(error.status) : "";
  } else if (error instanceof Error) {
    detail = error.message;
  }

  return (
    <div className="relative z-[1] flex min-h-screen items-center justify-center">
      <div className="p-20 text-center">
        <h1 className="mb-4 text-4xl font-bold text-gray-900 dark:text-gray-100">Oops!</h1>
        <p className="mb-6 text-lg text-gray-600 dark:text-gray-300">Sorry, something went wrong</p>
        <p className="mb-6 text-sm text-gray-500 dark:text-gray-400">{message}</p>
        {detail ? <p className="mb-6 text-xs text-gray-400">{detail}</p> : null}
        <div className="flex items-center justify-center gap-4">
          <a
            href="/"
            className="inline-block rounded-lg bg-blue-600 px-6 py-3 text-white transition-colors hover:bg-blue-700"
          >
            Go home
          </a>
        </div>
      </div>
    </div>
  );
}
