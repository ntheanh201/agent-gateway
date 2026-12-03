export interface AdminOAuthClient {
  id: string;
  clientId: string;
  name?: string | null;
  clientUri?: string | null;
  logoUri?: string | null;
  redirectUris?: string[];
  grantTypes?: string[];
  responseTypes?: string[];
  tokenEndpointAuthMethod?: string | null;
  scope?: string | null;
  contacts?: string[];
  tosUri?: string | null;
  policyUri?: string | null;
  softwareId?: string | null;
  softwareVersion?: string | null;
  ownerId?: string | null;
  ownerEmail?: string | null;
  createdAt?: string | null;
  modifiedAt?: string | null;
  authorizationCount?: number;
  activeTokenCount?: number;
}

export interface OAuthClientFormValues {
  client_name: string;
  token_endpoint_auth_method: string;
  redirect_uris: string[];
  grant_types: string[];
  response_types: string[];
  scope: string;
  client_uri: string;
  logo_uri: string;
  contacts: string[];
  tos_uri: string;
  policy_uri: string;
  software_id: string;
  software_version: string;
}

export function emptyOAuthClientForm(): OAuthClientFormValues {
  return {
    client_name: "",
    token_endpoint_auth_method: "client_secret_post",
    redirect_uris: [""],
    grant_types: ["authorization_code", "refresh_token"],
    response_types: ["code"],
    scope: "",
    client_uri: "",
    logo_uri: "",
    contacts: [],
    tos_uri: "",
    policy_uri: "",
    software_id: "",
    software_version: "",
  };
}
