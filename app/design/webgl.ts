let webGL2Supported: boolean | undefined;

/** The Three.js scenes require WebGL2. Release the probe before either mounts. */
export function hasWebGL2(): boolean {
  if (typeof document === 'undefined') return false;
  if (webGL2Supported !== undefined) return webGL2Supported;
  try {
    const gl = document.createElement('canvas').getContext('webgl2');
    gl?.getExtension('WEBGL_lose_context')?.loseContext();
    webGL2Supported = gl !== null;
  } catch {
    webGL2Supported = false;
  }
  return webGL2Supported;
}
