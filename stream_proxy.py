# stream_proxy.py — mountable streaming URL proxy
# deps: fastapi, httpx
import httpx
from fastapi import APIRouter, Request, Response
from fastapi.responses import StreamingResponse

CHUNK = 64 * 1024

client = httpx.AsyncClient(
    follow_redirects=True,
    timeout=httpx.Timeout(connect=30, read=None, write=30, pool=30),
)

def create_proxy_router(token: str = "") -> APIRouter:
    r = APIRouter(prefix="/proxy", tags=["stream-proxy"])

    @r.get("/dl")
    async def dl(u: str, request: Request):
        if token and request.query_params.get("t") != token:
            return Response("forbidden", status_code=403)
        if not (u.startswith("http://") or u.startswith("https://")):
            return Response("bad url", status_code=400)

        headers = {}
        rng = request.headers.get("range")
        if rng:
            headers["Range"] = rng

        req = client.build_request("GET", u, headers=headers)
        try:
            upstream = await client.send(req, stream=True)
        except httpx.HTTPError as e:
            return Response(f"upstream error: {e}", status_code=502)

        if upstream.status_code >= 400:
            await upstream.aclose()
            return Response(f"upstream status {upstream.status_code}", status_code=502)

        out = {"accept-ranges": "bytes"}
        if "content-length" in upstream.headers:
            out["content-length"] = upstream.headers["content-length"]
        if "content-disposition" in upstream.headers:
            out["content-disposition"] = upstream.headers["content-disposition"]

        async def stream():
            try:
                async for chunk in upstream.aiter_bytes(CHUNK):
                    yield chunk
            finally:
                await upstream.aclose()

        return StreamingResponse(
            stream(),
            status_code=upstream.status_code,
            media_type=upstream.headers.get("content-type", "application/octet-stream"),
            headers=out,
        )

    return r