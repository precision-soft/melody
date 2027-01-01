package main

import (
    "bytes"
    "crypto/sha256"
    "encoding/hex"
    "encoding/xml"
    "io"
    "net/http"
    "net/url"
    "os"
    "strings"
)

const productPictureLabel = "product picture"

/* exampleV4PictureBucket mirrors the fourth major's S3_BUCKET; exampleProductPictureMaximumBytes and exampleProductPictureMaxBodyBytes mirror service.ProductPictureMaximumBytes and the picture route's own cap */
const (
    exampleV4PictureBucket            = "melody-example"
    exampleProductPictureMaximumBytes = 1 << 20
    exampleProductPictureMaxBodyBytes = exampleProductPictureMaximumBytes + 64<<10
)

type productPicturePayload struct {
    Id         string `json:"id"`
    HasPicture bool   `json:"hasPicture"`
}

func productPicturePath(productId string) string {
    return "/products/api/picture/" + url.PathEscape(productId) + "/"
}

func productPicturePng(size int) []byte {
    return append([]byte("\x89PNG\x0D\x0A\x1A\x0A"), bytes.Repeat([]byte{7}, size)...)
}

/* runProductPictureCheck drives the fourth major's product picture through its doors and reads the bucket out of band: the upload takes a multipart part whose file name tries to climb into another product's folder and whose part header lies about its type, the key is drawn by the server under the product's own folder and never answered, the read streams the very bytes, the type and size refusals write nothing, a replacement leaves one object, and the product's delete leaves none. The removed generic doors answer 404. */
func runProductPictureCheck(target supervisedExample, redisAddress string) {
    if "" == redisAddress {
        skip("%s: REDIS_ADDRESS is cleared, so the write budget an earlier section spent cannot be reset and the section's seven writes would be refused", productPictureLabel)

        return
    }

    resetExampleRateLimitCounters(productPictureLabel, redisAddress, target.rateLimitPrefix())
    defer resetExampleRateLimitCounters(productPictureLabel, redisAddress, target.rateLimitPrefix())

    assertProductPictureAnonymousRefused(target.baseUrl)

    client := newSignedInLiveExampleClient(target, exampleHttpEditorUsername, exampleHttpEditorPassword)

    for _, door := range []struct{ method, path string }{{"POST", "/storage/object?key=e2e"}, {"GET", "/storage/object?key=e2e"}, {"GET", "/storage/object/link?key=e2e"}} {
        response := client.call(productPictureLabel, liveExampleRequest{method: door.method, path: door.path, contentType: "application/octet-stream", body: []byte("e2e")})
        requireLiveExampleStatus(productPictureLabel, "the removed door "+door.method+" "+door.path, response, http.StatusNotFound)
    }
    pass("%s: the generic object doors keyed by ?key= answer 404", productPictureLabel)

    productId := createProductPictureProbe(client)
    folderDigest := sha256.Sum256([]byte(productId))
    folder := "product/" + hex.EncodeToString(folderDigest[:]) + "/"
    /* the mint never hands a deleted product's id out again, but a reset does and a caller may supply one, so the folder may hold what an interrupted earlier run left; only the keys this run adds are measured */
    leftoverKeyList := listProductPictureKeys(folder)
    runKeys := func() []string {
        return productPictureKeysBeyond(listProductPictureKeys(folder), leftoverKeyList)
    }

    requireLiveExampleStatus(productPictureLabel, "the picture of a product without one", client.get(productPictureLabel, productPicturePath(productId)), http.StatusNotFound)

    picture := productPicturePng(200 << 10)
    envelope, contentType := buildMultipartEnvelope(map[string]string{"label": "a field ahead of the picture"}, "picture", "../../prod-1/stolen.png", picture)
    uploaded := client.call(productPictureLabel, liveExampleRequest{method: "POST", path: productPicturePath(productId), contentType: contentType, body: envelope})
    requireLiveExampleStatus(productPictureLabel, "a 200 KiB picture, past the application's body cap and under the route's", uploaded, http.StatusOK)

    payload := productPicturePayload{}
    decodeLiveExamplePayload(productPictureLabel, uploaded, &payload)
    if productId != payload.Id || false == payload.HasPicture || true == strings.Contains(uploaded.bodyText(), "product/") || true == strings.Contains(uploaded.bodyText(), exampleV4PictureBucket) {
        fail("%s: the upload answered %s, wanted the product holding a picture and neither the key nor the bucket", productPictureLabel, exampleTruncate(uploaded.bodyText()))
    }

    firstKeyList := runKeys()
    if 1 != len(firstKeyList) || true == strings.Contains(firstKeyList[0], "stolen") {
        fail("%s: the bucket holds %v under %s, wanted one key the server drew", productPictureLabel, firstKeyList, folder)
    }
    if strayList := listProductPictureKeys("product/"); true == strings.Contains(strings.Join(strayList, ","), "stolen") {
        fail("%s: a key carries the file name the client sent: %v", productPictureLabel, strayList)
    }
    pass("%s: the picture is stored under %s with a drawn key, the client's file name nowhere in the bucket (read out of band)", productPictureLabel, folder)

    read := client.get(productPictureLabel, productPicturePath(productId))
    if http.StatusOK != read.statusCode || false == bytes.Equal(picture, read.body) || "image/png" != read.headerList.Get("Content-Type") || "nosniff" != read.headerList.Get("X-Content-Type-Options") {
        fail("%s: the picture read answered %d %s (%d bytes), wanted 200 image/png nosniff and the uploaded %d bytes", productPictureLabel, read.statusCode, read.headerList.Get("Content-Type"), len(read.body), len(picture))
    }
    pass("%s: the picture route streams the uploaded bytes as image/png, the part's application/octet-stream header ignored", productPictureLabel)

    htmlEnvelope, htmlContentType := buildMultipartEnvelope(nil, "picture", "picture.png", []byte("<html><script>alert(1)</script></html>"))
    requireLiveExampleStatus(productPictureLabel, "an html part named picture.png", client.call(productPictureLabel, liveExampleRequest{method: "POST", path: productPicturePath(productId), contentType: htmlContentType, body: htmlEnvelope}), http.StatusUnsupportedMediaType)

    oversizeEnvelope, oversizeContentType := buildMultipartEnvelope(nil, "picture", "big.png", productPicturePng(exampleProductPictureMaximumBytes-7))
    requireLiveExampleStatus(productPictureLabel, "a picture one byte past 1 MiB", client.call(productPictureLabel, liveExampleRequest{method: "POST", path: productPicturePath(productId), contentType: oversizeContentType, body: oversizeEnvelope}), http.StatusRequestEntityTooLarge)

    overCapEnvelope, overCapContentType := buildMultipartEnvelope(nil, "picture", "huge.png", productPicturePng(exampleProductPictureMaxBodyBytes))
    requireLiveExampleStatus(productPictureLabel, "a body past the route's cap", client.call(productPictureLabel, liveExampleRequest{method: "POST", path: productPicturePath(productId), contentType: overCapContentType, body: overCapEnvelope}), http.StatusRequestEntityTooLarge)

    if keyList := runKeys(); 1 != len(keyList) || firstKeyList[0] != keyList[0] {
        fail("%s: the refused uploads changed the bucket: %v, wanted %v", productPictureLabel, keyList, firstKeyList)
    }
    pass("%s: an html part 415, a picture past 1 MiB 413, a body past the route's cap 413, the stored picture untouched", productPictureLabel)

    gifPicture := append([]byte("GIF89a"), bytes.Repeat([]byte{9}, 64)...)
    gifEnvelope, gifContentType := buildMultipartEnvelope(nil, "picture", "b.gif", gifPicture)
    requireLiveExampleStatus(productPictureLabel, "a replacing picture", client.call(productPictureLabel, liveExampleRequest{method: "POST", path: productPicturePath(productId), contentType: gifContentType, body: gifEnvelope}), http.StatusOK)

    secondKeyList := runKeys()
    if 1 != len(secondKeyList) || firstKeyList[0] == secondKeyList[0] {
        fail("%s: after a replacement the bucket holds %v, wanted one new key in place of %s", productPictureLabel, secondKeyList, firstKeyList[0])
    }

    replaced := client.get(productPictureLabel, productPicturePath(productId))
    if http.StatusOK != replaced.statusCode || false == bytes.Equal(gifPicture, replaced.body) || "image/gif" != replaced.headerList.Get("Content-Type") {
        fail("%s: after the replacement the read answered %d %s, wanted the gif", productPictureLabel, replaced.statusCode, replaced.headerList.Get("Content-Type"))
    }
    pass("%s: a replacement stores a new object, deletes the old one and is read as image/gif", productPictureLabel)

    deleted := client.call(productPictureLabel, liveExampleRequest{method: "DELETE", path: "/products/api/delete/" + url.PathEscape(productId) + "/"})
    requireLiveExampleStatus(productPictureLabel, "the probe product's delete", deleted, http.StatusOK)

    if keyList := runKeys(); 0 != len(keyList) {
        fail("%s: the deleted product's picture is still in the bucket: %v", productPictureLabel, keyList)
    }
    requireLiveExampleStatus(productPictureLabel, "the picture of the deleted product", client.get(productPictureLabel, productPicturePath(productId)), http.StatusNotFound)
    pass("%s: the product's delete removed its picture from the bucket (read out of band) and the picture route answers 404", productPictureLabel)
}

func createProductPictureProbe(client *liveExampleClient) string {
    created := client.call(productPictureLabel, liveExampleRequest{
        method:      "POST",
        path:        "/products/api/create/",
        contentType: "application/json",
        body:        []byte(`{"name":"Picture probe","description":"e2e picture","categoryId":"cat-1","price":1,"currencyId":"cur-eur","stock":1}`),
    })
    requireLiveExampleStatus(productPictureLabel, "the probe product's creation", created, http.StatusCreated)

    payload := productPicturePayload{}
    decodeLiveExamplePayload(productPictureLabel, created, &payload)
    if "" == payload.Id || true == payload.HasPicture {
        fail("%s: the probe product was created as %s, wanted an id and no picture", productPictureLabel, exampleTruncate(created.bodyText()))
    }

    return payload.Id
}

func productPictureKeysBeyond(keyList []string, leftoverKeyList []string) []string {
    beyond := []string{}
    for _, key := range keyList {
        leftover := false
        for _, earlier := range leftoverKeyList {
            if earlier == key {
                leftover = true
            }
        }

        if false == leftover {
            beyond = append(beyond, key)
        }
    }

    return beyond
}

/* listProductPictureKeys lists the bucket under the prefix straight from the object store, which the development localstack answers unsigned */
func listProductPictureKeys(prefix string) []string {
    endpoint := os.Getenv("MINIO_ENDPOINT")
    if "" == endpoint {
        endpoint = "localstack:4566"
    }

    response, getErr := http.Get("http://" + endpoint + "/" + exampleV4PictureBucket + "?list-type=2&prefix=" + url.QueryEscape(prefix))
    if nil != getErr {
        fail("%s: list the bucket under %s: %v", productPictureLabel, prefix, getErr)
    }
    defer response.Body.Close()

    body, _ := io.ReadAll(response.Body)
    if http.StatusOK != response.StatusCode {
        fail("%s: the bucket listing under %s answered %d: %s", productPictureLabel, prefix, response.StatusCode, exampleTruncate(string(body)))
    }

    listing := struct {
        Contents []struct {
            Key string `xml:"Key"`
        } `xml:"Contents"`
    }{}
    if decodeErr := xml.Unmarshal(body, &listing); nil != decodeErr {
        fail("%s: decode the bucket listing: %v", productPictureLabel, decodeErr)
    }

    keyList := []string{}
    for _, content := range listing.Contents {
        keyList = append(keyList, content.Key)
    }

    return keyList
}

/* the firewall answers an anonymous caller before any handler runs, so nothing reaches the store */
func assertProductPictureAnonymousRefused(baseUrl string) {
    client := newLiveExampleClient(baseUrl)

    envelope, contentType := buildMultipartEnvelope(nil, "picture", "a.png", productPicturePng(16))
    if response := client.call(productPictureLabel, liveExampleRequest{method: "POST", path: productPicturePath("prod-1"), contentType: contentType, body: envelope}); http.StatusUnauthorized != response.statusCode {
        fail("%s: an anonymous upload answered %d, wanted 401: %s", productPictureLabel, response.statusCode, exampleTruncate(response.bodyText()))
    }

    if response := client.get(productPictureLabel, productPicturePath("prod-1")); http.StatusUnauthorized != response.statusCode {
        fail("%s: an anonymous read answered %d, wanted 401: %s", productPictureLabel, response.statusCode, exampleTruncate(response.bodyText()))
    }

    pass("%s: anonymous, the upload and the read answer 401", productPictureLabel)
}
