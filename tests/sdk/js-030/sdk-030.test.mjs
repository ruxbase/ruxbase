// Compatibility tests of the official PocketBase JS SDK 0.30.0 against a running ruxbase server.
//
// Focuses on v0.30.0 additions (tokenKeyChanged auth invalidation, tokenPayload getter,
// autoAuthRefresh toggle, realtime reconnect on auth state change) alongside core CRUD/SSE parity.
//
// Environment variables:
//   RUXBASE_URL                         the server url (eg. http://127.0.0.1:8095)
//   RUXBASE_EMAIL / RUXBASE_PASSWORD    the credentials of an existing superuser
//
// Run with scripts/sdk-test.sh.

import assert from "node:assert/strict";
import { after, before, describe, test } from "node:test";
import { EventSource } from "eventsource";
import PocketBase from "pocketbase";
import { readFile } from "node:fs/promises";

globalThis.EventSource = EventSource;

const url = process.env.RUXBASE_URL || "http://127.0.0.1:8095";
const suffix = Date.now().toString(36);
const postsName = "sdk030_posts_" + suffix;

const superuser = new PocketBase(url);
superuser.autoCancellation(false);
superuser.autoAuthRefresh(false);

function newClient() {
    const pb = new PocketBase(url);
    pb.autoCancellation(false);
    pb.autoAuthRefresh(false);
    return pb;
}

async function newUser(name) {
    const email = `${name}_030_${suffix}@example.com`;
    const password = "1234567890";

    const pb = newClient();
    const record = await pb.collection("users").create({ email, password, passwordConfirm: password, name });
    await pb.collection("users").authWithPassword(email, password);

    return { pb, record, email, password };
}

function waitFor(events, predicate, timeout = 10000) {
    return new Promise((resolve, reject) => {
        const started = Date.now();
        const check = () => {
            const found = events.find(predicate);
            if (found) {
                return resolve(found);
            }
            if (Date.now() - started > timeout) {
                return reject(new Error("timeout waiting for the realtime event"));
            }
            setTimeout(check, 50);
        };
        check();
    });
}

let usersCol;
const createdUsers = [];

before(async () => {
    const pkgRaw = await readFile(new URL("./node_modules/pocketbase/package.json", import.meta.url), "utf8");
    const pkg = JSON.parse(pkgRaw);
    assert.equal(pkg.version, "0.30.0", "expected installed pocketbase SDK version to be strictly 0.30.0");

    await superuser.collection("_superusers").authWithPassword(process.env.RUXBASE_EMAIL, process.env.RUXBASE_PASSWORD);
    usersCol = await superuser.collections.getOne("users");

    await superuser.collections.create({
        name: postsName,
        type: "base",
        fields: [
            { name: "title", type: "text", required: true },
            { name: "published", type: "bool" },
            { name: "author", type: "relation", collectionId: usersCol.id, maxSelect: 1 },
            { name: "created", type: "autodate", onCreate: true },
            { name: "updated", type: "autodate", onCreate: true, onUpdate: true },
        ],
        listRule: "published = true || author = @request.auth.id",
        viewRule: "published = true || author = @request.auth.id",
        createRule: "@request.auth.id != '' && author = @request.auth.id",
        updateRule: "author = @request.auth.id",
        deleteRule: "author = @request.auth.id",
    });
});

after(async () => {
    await superuser.collections.delete(postsName).catch(() => {});
    for (const user of createdUsers) {
        user.pb.realtime.unsubscribe().catch(() => {});
        await superuser.collection("users").delete(user.record.id).catch(() => {});
    }
});

describe("pocketbase sdk 0.30.0 compatibility", () => {
    test("tokenPayload getter exposes decoded JWT claims", async () => {
        const user = await newUser("payload");
        createdUsers.push(user);

        assert.equal(user.pb.authStore.tokenPayload.id, user.record.id);
        assert.equal(user.pb.authStore.tokenPayload.type, "auth");
        assert.equal(user.pb.authStore.tokenPayload.collectionId, usersCol.id);

        const guest = newClient();
        assert.deepEqual(guest.authStore.tokenPayload, {});
    });

    test("non-credential update does not emit tokenKeyChanged or clear authStore", async () => {
        const user = await newUser("nocred");
        createdUsers.push(user);
        const origToken = user.pb.authStore.token;

        const updated = await user.pb.collection("users").update(user.record.id, { name: "renamed" });
        assert.equal(updated.name, "renamed");
        assert.equal(updated.tokenKeyChanged, undefined);
        assert.equal(user.pb.authStore.isValid, true);
        assert.equal(user.pb.authStore.token, origToken);

        const refreshed = await user.pb.collection("users").authRefresh();
        assert.equal(refreshed.record.tokenKeyChanged, undefined);
    });

    test("password update emits tokenKeyChanged:true, clears authStore, and invalidates old token", async () => {
        const user = await newUser("pwchange");
        createdUsers.push(user);
        const oldToken = user.pb.authStore.token;

        const updated = await user.pb.collection("users").update(user.record.id, {
            oldPassword: user.password,
            password: "newpassword1234",
            passwordConfirm: "newpassword1234",
        });

        assert.equal(updated.tokenKeyChanged, true);
        assert.equal("tokenKey" in updated, false);
        assert.equal(user.pb.authStore.isValid, false);
        assert.equal(user.pb.authStore.token, "");

        // old token must be rejected by the server
        const stale = newClient();
        stale.authStore.save(oldToken, user.record);
        await assert.rejects(
            () => stale.collection("users").authRefresh(),
            (err) => err.status === 401,
        );

        // fresh login with the new password succeeds and does not emit tokenKeyChanged
        const auth = await user.pb.collection("users").authWithPassword(user.email, "newpassword1234");
        assert.equal(auth.record.tokenKeyChanged, undefined);
        assert.equal(user.pb.authStore.isValid, true);
    });

    test("superuser email update emits tokenKeyChanged:true and clears authStore", async () => {
        const email = `su_030_${suffix}@example.com`;
        const newEmail = `su_030_new_${suffix}@example.com`;
        const password = "superpassword123";

        const suRec = await superuser.collection("_superusers").create({ email, password, passwordConfirm: password });
        try {
            const suClient = newClient();
            await suClient.collection("_superusers").authWithPassword(email, password);
            const oldToken = suClient.authStore.token;

            const updated = await suClient.collection("_superusers").update(suRec.id, { email: newEmail });
            assert.equal(updated.tokenKeyChanged, true);
            assert.equal(suClient.authStore.isValid, false);

            const stale = newClient();
            stale.authStore.save(oldToken, suRec);
            await assert.rejects(
                () => stale.collection("_superusers").authRefresh(),
                (err) => err.status === 401,
            );
        } finally {
            await superuser.collection("_superusers").delete(suRec.id).catch(() => {});
        }
    });

    test("getOne, getList, and realtime SSE update never expose tokenKeyChanged", async () => {
        const user = await newUser("rtclean");
        createdUsers.push(user);

        const events = [];
        await superuser.collection("users").subscribe(user.record.id, (e) => events.push(e));
        try {
            // password update via superuser rotates tokenKey
            const updated = await superuser.collection("users").update(user.record.id, {
                password: "rotatedpassword123",
                passwordConfirm: "rotatedpassword123",
            });
            assert.equal(updated.tokenKeyChanged, true);

            const event = await waitFor(events, (e) => e.action === "update" && e.record.id === user.record.id);
            assert.equal(event.record.tokenKeyChanged, undefined);
            assert.equal("tokenKey" in event.record, false);

            const fetched = await superuser.collection("users").getOne(user.record.id);
            assert.equal(fetched.tokenKeyChanged, undefined);

            const list = await superuser.collection("users").getList(1, 20, { filter: `id = "${user.record.id}"` });
            assert.equal(list.items.length, 1);
            assert.equal(list.items[0].tokenKeyChanged, undefined);
        } finally {
            await superuser.collection("users").unsubscribe(user.record.id).catch(() => {});
        }
    });

    test("CRUD, realtime, and health work on SDK 0.30.0", async () => {
        const user = await newUser("crud");
        createdUsers.push(user);

        const health = await newClient().health.check();
        assert.equal(health.code, 200);

        const events = [];
        await user.pb.collection(postsName).subscribe("*", (e) => events.push(e));
        try {
            const rec = await user.pb.collection(postsName).create({ title: "v030", author: user.record.id });
            const created = await waitFor(events, (e) => e.action === "create" && e.record.id === rec.id);
            assert.equal(created.record.title, "v030");

            await user.pb.collection(postsName).update(rec.id, { title: "v030-updated" });
            const updated = await waitFor(events, (e) => e.action === "update" && e.record.id === rec.id);
            assert.equal(updated.record.title, "v030-updated");

            await user.pb.collection(postsName).delete(rec.id);
            await waitFor(events, (e) => e.action === "delete" && e.record.id === rec.id);
        } finally {
            await user.pb.collection(postsName).unsubscribe("*").catch(() => {});
        }
    });
});
