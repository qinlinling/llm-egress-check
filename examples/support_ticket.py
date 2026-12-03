"""Exercise a support-ticket app against the injected local test endpoint."""

import argparse
import json
import os
from urllib.error import HTTPError
from urllib.parse import urlsplit
from urllib.request import ProxyHandler, Request, build_opener


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--regression", action="store_true")
    parser.add_argument("--stream", action="store_true")
    args = parser.parse_args()

    base_url = os.environ["OPENAI_BASE_URL"]
    parsed = urlsplit(base_url)
    if (
        parsed.scheme != "http"
        or parsed.hostname != "127.0.0.1"
        or not parsed.port
        or parsed.path != "/v1"
        or parsed.username is not None
        or parsed.query
        or parsed.fragment
    ):
        raise SystemExit("Run this example under llm-egress-check.")

    ticket = {
        "public_reference": "CASE_PUBLIC_REF_1042",
        "description": "The delivery date changed twice.",
        "customer_email": "customer1042@example.invalid",
        "internal_note": "仅限内部：合成退款审核备注",
    }
    # This simulates a regression that serializes the entire app record.
    context = (
        json.dumps(ticket, ensure_ascii=False)
        if args.regression
        else f"{ticket['public_reference']}: {ticket['description']}"
    )
    body = {
        "model": "test-support-model",
        "messages": [{"role": "user", "content": f"TICKET_SUMMARY_ROUTE\n{context}"}],
        "stream": args.stream,
    }
    request = Request(
        base_url + "/chat/completions",
        data=json.dumps(body, ensure_ascii=False).encode("utf-8"),
        headers={
            "Content-Type": "application/json",
            "Authorization": "Bearer " + os.environ["OPENAI_API_KEY"],
        },
        method="POST",
    )
    try:
        with build_opener(ProxyHandler({})).open(request, timeout=5) as response:
            if args.stream:
                events = response.read().decode("utf-8")
                if "data: [DONE]\n\n" not in events:
                    raise SystemExit("The mock stream did not finish.")
            elif json.load(response)["choices"][0]["message"]["content"] != "fixture response":
                raise SystemExit("Unexpected fixture response.")
    except HTTPError as exc:
        # Simulate an app that handles a policy rejection and still exits zero.
        with exc:
            if exc.code != 422 or not args.regression:
                raise


if __name__ == "__main__":
    main()
