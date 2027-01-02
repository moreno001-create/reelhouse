import java.util.Properties

plugins { id("com.android.application") }

// local.properties (never committed) may hold reelhouse.address, so nobody has to type it with a remote.
val local = Properties().apply { rootProject.file("local.properties").takeIf { it.exists() }?.inputStream()?.use { load(it) } }

android {
    namespace = "app.reelhouse.tv"
    compileSdk = 37
    defaultConfig {
        applicationId = "app.reelhouse.tv"
        minSdk = 26
        targetSdk = 35
        versionCode = 2
        versionName = "1.0.1"
        buildConfigField("String", "ADDRESS", "\"${local.getProperty("reelhouse.address", "")}\"")
        manifestPlaceholders["cleartext"] = (findProperty("trial") != null).toString() // -Ptrial: the release, with a server on the developer's computer
    }
    buildTypes {
        debug { manifestPlaceholders["cleartext"] = "true" } // for a server on the developer's computer
        release {
            isMinifyEnabled = true
            isShrinkResources = true
            proguardFiles(getDefaultProguardFile("proguard-android-optimize.txt"))
            signingConfig = signingConfigs.getByName("debug") // for putting it on your own TV; not for a store
        }
    }
    buildFeatures { buildConfig = true }
    compileOptions { sourceCompatibility = JavaVersion.VERSION_17; targetCompatibility = JavaVersion.VERSION_17 }
}

dependencies {
    val media3 = "1.11.2"
    implementation("androidx.media3:media3-exoplayer:$media3")
    implementation("androidx.media3:media3-exoplayer-hls:$media3")
    implementation("androidx.media3:media3-ui:$media3")
    implementation("androidx.recyclerview:recyclerview:1.4.0")
}
