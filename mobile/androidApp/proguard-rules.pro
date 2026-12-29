# Supplement the optimized Android defaults and each library's consumer rules.
# Retain release mapping.txt alongside the build for retracing.
-keepattributes SourceFile,LineNumberTable
-keepattributes Signature,InnerClasses,EnclosingMethod,RuntimeVisibleAnnotations,AnnotationDefault

# Wire adapter strings use the fully qualified type and public ADAPTER field.
# Allow unused messages to disappear, including their generated adapter classes.
-keepnames class jsr.v1.**
-keepclassmembers class jsr.v1.** {
    public static final com.squareup.wire.ProtoAdapter ADAPTER;
    @com.squareup.wire.WireField <fields>;
}
-keepclassmembers class com.squareup.wire.** {
    public static final com.squareup.wire.ProtoAdapter *;
}

# Ktor's JVM engine discovery and coroutine dispatcher service entries.
-keep,allowoptimization class ** implements io.ktor.client.HttpClientEngineContainer {
    public <init>();
}
-keepnames interface kotlinx.coroutines.internal.MainDispatcherFactory
-keep,allowoptimization class ** implements kotlinx.coroutines.internal.MainDispatcherFactory {
    public <init>();
}
-keepclassmembers,allowoptimization class kotlinx.coroutines.** {
    volatile <fields>;
}

# OkHttp locates public suffix data relative to its package.
-keepnames class okhttp3.internal.publicsuffix.**
-keepnames class okhttp3.** implements javax.net.ssl.TrustManager

# Coil 3 discovers optional components via ServiceLoader.
-keep,allowoptimization class coil3.** implements coil3.util.DecoderServiceLoaderTarget {
    public <init>();
}
-keep,allowoptimization class coil3.** implements coil3.util.FetcherServiceLoaderTarget {
    public <init>();
}

# SQLDelight uses direct calls. Preserve driver names in database diagnostics.
-keepnames class app.cash.sqldelight.** implements app.cash.sqldelight.db.SqlDriver

# Room derives the implementation name from the database class and calls
# its no-arg constructor reflectively, including androidx.work.impl.WorkDatabase_Impl.
-keep,allowoptimization class ** extends androidx.room.RoomDatabase {
    <init>();
}

# WorkManager loads persisted worker names and App Startup reads manifest entries.
-keep,allowoptimization class ** extends androidx.work.ListenableWorker {
    public <init>(android.content.Context, androidx.work.WorkerParameters);
}
-keep,allowoptimization class ** implements androidx.startup.Initializer {
    public <init>();
}

# FCM services are instantiated by Android. Leave unrelated SDK code shrinkable.
-keep,allowoptimization class com.google.firebase.messaging.** extends android.app.Service {
    public <init>();
}
-keep,allowoptimization class tech.jamshedpur.app.push.** extends com.google.firebase.messaging.FirebaseMessagingService {
    public <init>();
    public void onMessageReceived(com.google.firebase.messaging.RemoteMessage);
    public void onNewToken(java.lang.String);
}
