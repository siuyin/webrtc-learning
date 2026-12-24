## Run the application
WebRTC requires a secure browser context. localhost qualifies, so we can use a simple local HTTP server.

From the 01-browser-hello directory:
python3 -m http.server 8000


Open two browser tabs:
- Tab A: http://localhost:8000
- Tab B: http://localhost:8000

Both tabs run exactly the same JavaScript. Their roles are determined by which buttons you press.

## Perform the connection
Follow these steps in order.  
1. Create the offer on Tab A
   
   Click Create Offer.
   
   Copy the contents of the Local offer textarea.

2. Accept the offer on Tab B
   
   Paste the copied offer into Remote offer.
   
   Click Accept Offer.
   
   Copy the generated Local answer.

3. Complete negotiation on Tab A
   
   Paste Tab B's answer into Remote answer.
   
   Click Accept Answer.

4. Send a message
   
   Wait for the DataChannel to open.
   
   Type Hello World! in Tab A and click Send.

Expected result  
Tab B should display:
```
Received: Hello World!
```

You can also send a message in the opposite direction.
