# Sample

The Sample describes several demos of quickly spinning up different Prebid Server instances with various preset configurations. These samples are intended for audiences with little knowledge about Prebid Server and plan to play around with it locally and see how it works.

# Installation

In the Sample, we use `docker` and `docker-compose` to instantiate examples; with docker providing a unified setup and interface,  you can spin up a demo server instance locally with only one command without knowing all the complexities.
The docker image used in `docker-compose.yml` is the `Dockerfile` residing in the root level of the repository. 

> [!NOTE] 
> Depending on what version of Docker is installed on your system, `docker-compose` might be considered deprecated.
>
> - Run `docker-compose` for docker compose version 1.X.
> - Run `docker compose` (without the dash) for docker compose versions 2.X and 3.X. 
>
> For more details please refer to the [History and development of Docker compose](https://docs.docker.com/compose/intro/history/). 

## Option 1 - Standard Docker Engine
Install `docker` and `docker-compose` via the [official docker page](https://docs.docker.com/compose/install/#scenario-one-install-docker-desktop). If you cannot use the official docker engine due to restrictions of its license, see the option below about using Podman instead of Docker. 

## Option 2 - Podman
From MacOS, you can use [podman](https://podman.io/) with these additional steps:

```sh
$ brew install podman docker-compose
$ podman machine init
$ podman machine set --rootful
$ podman machine start
```

# Examples

## Common File & Structures
All required files for each example are stored in a folder that follows the name pattern <number>_<name>. The `<number>` suggests its order and `<name`>` describes its title.

The following files will be present for every example and are exclusively catered to that example.
1. `app.yaml` - the prebid server app config.
2. `pbjs.html` - the HTML file with `Prebid JS` integration and communicates with the Prebid Server. It also provides a detailed explanation of the example.
3. `*.json` - additional files required to support the example. e.g. stored request and stored response.

## Common steps 

```sh
#1 - To get to the sample folder if you are on the root repository directory.
$ cd sample 

#2a - This command builds a new image, you should execute this command whenever the repository source code changes.
$ docker-compose build

#2b - Optionally you could run `docker-compose build --no-cache` if you want to build an completely new image without using cache but results in slower time to build it.
$ docker-compose build --no-cache

#3a - Spin up a corresponding sample in a container - see Steps for details 
$ docker-compose up <number>_<name>

#3b - Optionally you could use `--force-recreate` flag if you want to recreate the container every time you spin up the container.
$ docker-compose up <number>_<name> --force-recreate
```

### Detailed Steps
1. To prevent `app.yaml` from being overwritten by other config files. Ensure that `pbs.yaml` or `pbs.json` config file **MUST NOT** be present in the root directory of the repository.

2. Bring up an instance by running `docker-compose up <number>_<name>` in the `sample` folder.

3. Wait patiently until you see ` Admin server starting on: :6060` and `Main server starting on: :8000` in the command line output. This marks the Prebid Server instance finishing its initialization and is ready to serve the auction traffic.

4. you can copy the URL `http://localhost:8000/status` and paste it into your browser. You should see `ok` in the response which is another way to tell the Prebid Server that the main auction server is up and running.

5. Open a new tab in your browser and turn on the console UI. If you are using Chrome, you can right-click on the page and click `inspect`. Once the console UI is on, click on the `Network` tab to inspect the traffic later.

6. Copy the URL `http://localhost:8000/static/pbjs.html?pbjs_debug=true` into your browser. It starts the example immediately with debugging information from `Prebid JS`, and you can inspect the request and response between `Prebid JS` and `Prebid Server`.

7. After playing with the example, type `docker-compose down`. This is to shut down the existing Sample so you can start the next one you want to select.

## 002_ad_server_deals

Shows deal metadata from an ad server adapter (`seatbid[].bid[].ext.prebid.deal`) end to end: Prebid JS → Prebid Server → a fake bidder. It uses ports 8002 and 6062, so it can run next to `001_banner`.

- `echo` is a passthrough adapter for demos, debugging and end-to-end tests. It sends the bid request that Prebid Server made for the bidder to the endpoint from the host config, with no changes of its own, and returns the bids unchanged. It is disabled by default and has no endpoint of its own; this sample enables it in `app.yaml`:

  ```yaml
  adapters:
    echo:
      disabled: false
      endpoint: "http://echoserver:8080/bid"
  ```

- `echoserver` is the fake bidder. It runs in its own container and returns banner bids only. The bidder params of each impression tell it what to answer:

  | Params | Answer |
  |---|---|
  | `{}` | open market bid, random price |
  | `{"price": 6}` | open market bid, fixed price |
  | `{"price": 4, "dealid": "d1", "deal": {"type": 1, "cpm": 20, "priority": 1}}` | deal bid; `deal` is returned as `bid.ext.prebid.deal` |
  | `{"nobid": true}` | no bid |

- One adapter acts as several bidders. The page and `request.json` declare aliases of `echo` in `ext.prebid.aliases` and trust only `echoadserver` in `ext.prebid.as.apb`. The page uses `echoadserver`, `echossp`, `echossp2` and `echountrusted`. Each ad unit on the page is one scenario, for example a guaranteed deal against a higher open market bid. To add a scenario, add an entry to `scenarios` in `pbjs.html`.

- The second group of cards on the page shows the auction logic of Prebid Server: ranking by deal priority, `priority_offsets`, `pre-auction` mode, `short_circuit` and the floor from a deal. Each card sends one request straight to `/openrtb2/auction`, because these are settings of the whole request, and shows the winner Prebid Server picks and `ext.prebid.as` of the response. To add one, add an entry to `serverScenarios` in `pbjs.html`. The floor cards need price floors, which `app.yaml` enables.

An image built from an older checkout has no `echo` adapter, so build the image again first:

```sh
$ docker-compose build 002_ad_server_deals
$ docker-compose up 002_ad_server_deals
```

Open `http://localhost:8002/static/pbjs.html`, or send the request with curl:

```sh
$ curl -s -X POST localhost:8002/openrtb2/auction -H 'Content-Type: application/json' --data @002_ad_server_deals/request.json
```

`002_ad_server_deals/deal-scenario-matrix.html` is a standalone page; open it in a browser. It lists who wins an impression, the deal or the open market bid, for each combination of deal priority, `short_circuit`, auction mode and floor, as the draft specification describes them.

To run the matrix against the sample stack, open `http://localhost:8002/static/deal-scenario-run.html`. The page sends one request per matrix cell to `/openrtb2/auction` and shows the expected and the actual result side by side; a red cell is a difference. The mode switch at the top runs sections 1 and 2 in `parallel` or `pre-auction` mode.
