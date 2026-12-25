# My Pocket

A small offline tracker for your pocket balance, the things you could sell, and your net worth.

![Screenshot with sample data](screenshot.png)

## Features
- Pocket balance with money in, spend and set balance
- Inventory with your own price guess for each item
- Sell an item to move its money into your balance
- Net worth and a chart of how it changes over time
- Undo, search, backup and restore
- Data stays on your computer (`%APPDATA%\MyPocket` on Windows)

## Download (Windows)
Get `MyPocket.exe` from the Releases page and double-click it.
The app is not code-signed, so Windows may show a warning. Choose **More info**, then **Run anyway** if you trust this download.

It opens in an Edge or Chrome app window, or in your default browser.

## Build from source
Install [Go](https://go.dev/dl/) 1.22 or newer, then run:

    go build -ldflags "-H=windowsgui -s -w" -o MyPocket.exe .

On macOS or Linux run `go build` (these have had less or no testing on real machines).
