from py_clob_client.client import ClobClient
from py_clob_client.clob_types import OrderArgs, OrderType, ApiCreds
from py_clob_client.order_builder.constants import BUY
from dotenv import load_dotenv
import os

load_dotenv()

host = "https://clob.polymarket.com"
chain_id = 137
private_key = os.getenv("PRIVATE_KEY")

# Manually provided API Creds (from your input)
user_api_creds = ApiCreds(
    api_key="781950f4-a04a-9e11-69cb-94cb773a2cae",
    api_secret="KkBDC7ysfnd-aE_osIOaeuiFiCrS4POBwQy2vl-nFuw=",
    api_passphrase="ad724cb4426ce424ff8ad4ce376eac038129ecbbd06ca1cf4b734b1f113b7df8"
)

# Authentication Configuration (L1 -> L2)
signature_type = 2  # GNOSIS_SAFE / PROXY
funder_address = "0x4476Fe76b74d431B59BFf60c6337e4B0F4B177f6" # Your Proxy Address

print("Initializing ClobClient...")
try:
    client = ClobClient(
        host,
        key=private_key,
        chain_id=chain_id,
        signature_type=signature_type,
        funder=funder_address
    )
    # Explicitly set creds to be sure
    client.set_api_creds(user_api_creds)
    print("Client Initialized with Creds.")
except Exception as e:
    print(f"Error initializing client: {e}")
    exit(1)

# Using a hardcoded TokenID for testing (Example: 'Will Bitcoin hit 100k?')
# You might need to change this if the market is closed.
# For now, let's try to just GET orders first to verify Auth.
print("Testing Authentication via get_orders...")
try:
    orders = client.get_orders()
    print("Success! Open Orders:", orders)
except Exception as e:
    print(f"Auth Failed on get_orders: {e}")
    # Don't exit, try place order anyway to see the error there too
    
# Attempt to Place Order (if you want to risk it, usually Auth Check fails first)
# token_id = "your_valid_token_id_here" 
# ...
