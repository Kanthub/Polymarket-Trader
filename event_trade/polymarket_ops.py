from py_clob_client.client import ClobClient
from py_clob_client.clob_types import ApiCreds, OrderArgs, OrderType
from py_clob_client.constants import POLYGON
import os
import sys
import json

# Usage: python3 polymarket_ops.py <command> <args_json>
# Commands: place_order, get_orders

def get_client():
    host = "https://clob.polymarket.com"
    chain_id = POLYGON
    private_key = os.getenv("POLYMARKET_PRIVATE_KEY")
    api_key = os.getenv("POLYMARKET_API_KEY")
    api_secret = os.getenv("POLYMARKET_SECRET")
    passphrase = os.getenv("POLYMARKET_PASSPHRASE")
    
    if not private_key:
        raise ValueError("POLYMARKET_PRIVATE_KEY env var missing")

    creds = ApiCreds(api_key, api_secret, passphrase)
    
    funder_address = "0x4476Fe76b74d431B59BFf60c6337e4B0F4B177f6" # Proxy Address
    
    client = ClobClient(
        host,
        key=private_key,
        chain_id=chain_id,
        # creds=creds, # Don't pass creds in init, use set_api_creds
        signature_type=2, # Gnosis Safe (Proxy)
        funder=funder_address 
    )
    client.set_api_creds(creds)
    return client

def place_order(args):
    client = get_client()
    # args: token_id, price, size, side
    token_id = args.get("token_id")
    price = float(args.get("price"))
    size = float(args.get("size"))
    side = args.get("side").upper() # BUY/SELL
    
    # Create Order
    # py-clob-client uses create_and_post_order or create_order + post_order
    # Simplified: create_and_post_order expects OrderArgs
    
    order_args = OrderArgs(
        price=price,
        size=size,
        side=side,
        token_id=token_id,
    )
    
    resp = client.create_and_post_order(order_args)
    print(json.dumps(resp))

def get_orders(args):
    client = get_client()
    resp = client.get_orders()
    print(json.dumps(resp))

if __name__ == "__main__":
    if len(sys.argv) < 3:
        print(json.dumps({"error": "Usage: python3 polymarket_ops.py <command> <json_args>"}))
        sys.exit(1)
        
    command = sys.argv[1]
    raw_args = sys.argv[2]
    
    try:
        args = json.loads(raw_args)
        if command == "place_order":
            place_order(args)
        elif command == "get_orders":
            get_orders(args)
        else:
            print(json.dumps({"error": f"Unknown command {command}"}))
    except Exception as e:
        print(json.dumps({"error": str(e)}))
        sys.exit(1)
