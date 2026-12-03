import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { RouterProvider } from "react-router-dom";
import { router } from "@/app";
import { AuthProvider } from "@/contexts/auth";
import { RBACProvider } from "@/contexts/rbac";
import { OAuthClientCredentialsProvider } from "@/contexts/oauth-credentials";
import { ThemeProvider } from "@/contexts/theme";
import "@/index.css";

const rootElement = document.getElementById("root");
if (!rootElement) throw new Error("Root element not found");

createRoot(rootElement).render(
  <StrictMode>
    <ThemeProvider>
      <AuthProvider>
        <RBACProvider>
          <OAuthClientCredentialsProvider>
            <RouterProvider router={router} />
          </OAuthClientCredentialsProvider>
        </RBACProvider>
      </AuthProvider>
    </ThemeProvider>
  </StrictMode>,
);
